package dev.aura.mobile.ui.screens

import androidx.compose.animation.AnimatedContent
import androidx.compose.animation.AnimatedVisibility
import androidx.compose.animation.core.FastOutSlowInEasing
import androidx.compose.animation.core.tween
import androidx.compose.animation.fadeIn
import androidx.compose.animation.fadeOut
import androidx.compose.animation.slideInHorizontally
import androidx.compose.animation.slideInVertically
import androidx.compose.animation.slideOutHorizontally
import androidx.compose.animation.slideOutVertically
import androidx.compose.animation.togetherWith
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.gestures.detectHorizontalDragGestures
import androidx.compose.foundation.horizontalScroll
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.PaddingValues
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.layout.WindowInsets
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.ime
import androidx.compose.foundation.layout.navigationBars
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.sizeIn
import androidx.compose.foundation.layout.union
import androidx.compose.foundation.layout.windowInsetsPadding
import androidx.compose.foundation.lazy.LazyColumn
import androidx.compose.foundation.lazy.items
import androidx.compose.foundation.rememberScrollState
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.foundation.verticalScroll
import androidx.compose.material3.DrawerValue
import androidx.compose.material3.HorizontalDivider
import androidx.compose.material3.Icon
import androidx.compose.material3.IconButton
import androidx.compose.material3.MaterialTheme
import androidx.compose.material3.ModalNavigationDrawer
import androidx.compose.material3.Snackbar
import androidx.compose.material3.Text
import androidx.compose.material3.rememberDrawerState
import androidx.compose.runtime.Composable
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.collectAsState
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.hapticfeedback.HapticFeedbackType
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalHapticFeedback
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.IntOffset
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import dev.aura.mobile.network.RealtimeConnectionState
import dev.aura.mobile.protocol.CanvasPanel
import kotlinx.serialization.json.JsonObject
import dev.aura.mobile.protocol.FileAttachmentRef
import dev.aura.mobile.protocol.PersonaSummary
import dev.aura.mobile.protocol.ProjectSummary
import dev.aura.mobile.protocol.SessionSummary
import dev.aura.mobile.protocol.TalkBargeInAction
import dev.aura.mobile.protocol.TalkPhase
import dev.aura.mobile.protocol.TalkPreferences
import dev.aura.mobile.protocol.TalkSessionState
import dev.aura.mobile.ui.components.AuraActionButton
import dev.aura.mobile.ui.components.AuraBrandMark
import dev.aura.mobile.ui.components.AuraButtonVariant
import dev.aura.mobile.ui.components.AuraModalBottomSheet
import dev.aura.mobile.ui.components.AuraTabItem
import dev.aura.mobile.ui.components.AuraTabStrip
import dev.aura.mobile.ui.components.CanvasPanelContent
import dev.aura.mobile.ui.components.CanvasStatusDot
import dev.aura.mobile.ui.components.ImageLightboxOverlay
import dev.aura.mobile.ui.components.InboxItemCardCallbacks
import dev.aura.mobile.ui.components.OperationConfirmSheet
import dev.aura.mobile.ui.state.ConfigSectionTab
import dev.aura.mobile.ui.components.OperationDetailSheet
import dev.aura.mobile.ui.components.PlatformBackHandler
import dev.aura.mobile.ui.components.PlatformSystemBarEffect
import dev.aura.mobile.ui.components.RewindSheetContent
import dev.aura.mobile.ui.components.RunDetailSheetCallbacks
import dev.aura.mobile.ui.components.RunDetailSheetContent
import dev.aura.mobile.ui.components.TeamDiffSheet
import dev.aura.mobile.ui.components.TeamWorkCardCallbacks
import dev.aura.mobile.ui.components.SkillPickerSheet
import dev.aura.mobile.ui.components.UpdateAuraAppBlockingScreen
import dev.aura.mobile.ui.components.UpgradeServerBlockingScreen
import dev.aura.mobile.ui.components.UpgradeServerScreenCallbacks
import dev.aura.mobile.ui.components.canvasStatusColor
import dev.aura.mobile.ui.components.rememberReducedMotionEnabled
import dev.aura.mobile.ui.icons.AuraIcons
import dev.aura.mobile.ui.state.AddNodeRoleOption
import dev.aura.mobile.ui.state.AppRoute
import dev.aura.mobile.ui.state.AstralRemoteCallbacks
import dev.aura.mobile.ui.state.filterPendingDesktopApprovals
import dev.aura.mobile.ui.state.AuraAppController
import dev.aura.mobile.ui.state.AuraUiState
import dev.aura.mobile.ui.state.DevicesAndNodesTab
import dev.aura.mobile.ui.state.defaultPersonaDisplayName
import dev.aura.mobile.ui.state.displayName
import dev.aura.mobile.ui.state.filterPersonas
import dev.aura.mobile.ui.state.monogramLetter
import dev.aura.mobile.ui.state.orderPersonas
import dev.aura.mobile.ui.state.visibleChatPersonas
import dev.aura.mobile.ui.state.panelsForSession
import dev.aura.mobile.ui.state.projectAccentColor
import dev.aura.mobile.ui.state.projectIconVector
import dev.aura.mobile.ui.state.resolveLinkedApproval
import dev.aura.mobile.ui.state.resolvePendingClarification
import dev.aura.mobile.ui.state.sortCanvasPanels
import dev.aura.mobile.ui.state.sortProjectsForDisplay
import dev.aura.mobile.ui.theme.AuraRadius
import dev.aura.mobile.ui.theme.AuraTheme
import dev.aura.mobile.ui.theme.LocalAuraColors
import dev.aura.mobile.ui.theme.LocalAuraMonoFont
import kotlinx.coroutines.delay
import kotlinx.coroutines.launch
import kotlin.math.abs
import kotlin.math.roundToInt

internal fun isHorizontalSubRoute(route: AppRoute): Boolean = when (route) {
    AppRoute.SETTINGS,
    AppRoute.INBOX,
    AppRoute.OPERATIONS,
    AppRoute.PLUGINS_HUB,
    AppRoute.INTEGRATIONS,
    AppRoute.WORKSPACE_HUB,
    AppRoute.TEAM,
    -> true
    else -> false
}

private fun buildTeamWorkCardCallbacks(
    controller: AuraAppController,
): TeamWorkCardCallbacks = TeamWorkCardCallbacks(
    onOpenTask = { groupId, position -> controller.selectTeamTask(groupId, position) },
    onOpenChat = { sessionId -> controller.openSession(sessionId) },
    onStopGroup = { group -> controller.stopTeamGroup(group) },
    onFinishGroup = { group -> controller.finishTeamGroup(group) },
    onExtendGroup = { group -> controller.extendTeamGroup(group) },
    onRetryGroup = { group -> controller.retryTeamGroup(group) },
    onAnswerQuestion = { group, tokenId, answer -> controller.answerTeamQuestion(group, tokenId, answer) },
    onResolveApproval = { group, tokenId, action -> controller.resolveTeamApproval(group, tokenId, action) },
    onInspectApproval = { tokenId -> controller.inspectApproval(tokenId) },
    onMergeChanges = { group, childId, strategy -> controller.mergeTeamChanges(group, childId, strategy) },
    onInspectChanges = { group, task -> controller.inspectTeamChanges(group, task) },
    onDiscardChanges = { group, childId -> controller.discardTeamChanges(group, childId) },
    onReadPrivate = { group, task -> controller.readPrivateTeamTask(group, task) },
    onClosePrivateOutput = { groupId -> controller.closeInlinePrivateOutput(groupId) },
)

private fun buildInboxItemCardCallbacks(
    controller: AuraAppController,
    callbacks: AuraAppRootCallbacks,
): InboxItemCardCallbacks = InboxItemCardCallbacks(
    onResolveApproval = { item, action -> controller.resolveInboxApproval(item, action) },
    onLoadFullArguments = { item -> controller.loadInboxFullArguments(item) },
    onApproveGuestPairing = { item, code -> controller.approveInboxGuestPairing(item, code) },
    onDenyGuestPairing = { item -> controller.denyInboxGuestPairing(item) },
    onAnswerQuestion = { item, answers, freeText -> controller.answerInboxQuestion(item, answers, freeText) },
    onReplyVisitor = { item, text -> controller.replyInboxVisitor(item, text) },
    onReleaseVisitor = { item -> controller.releaseInboxVisitor(item) },
    onAllowMoreTeamLimit = { item, usd -> controller.allowMoreInboxTeamLimit(item, usd) },
    onFinishTeamLimit = { item -> controller.finishInboxTeamLimit(item) },
    onApproveWorkflow = { item -> controller.approveInboxWorkflow(item) },
    onRejectWorkflow = { item -> controller.rejectInboxWorkflow(item) },
    onOpenWorkflow = { item -> controller.openInboxWorkflow(item) },
    onApproveGoal = { item, budget -> controller.approveInboxGoal(item, budget) },
    onRejectGoal = { item -> controller.rejectInboxGoal(item) },
    onApproveImprovement = { item -> controller.approveInboxImprovement(item) },
    onRejectImprovement = { item -> controller.rejectInboxImprovement(item) },
    onMarkUnsure = { item, succeeded -> controller.markInboxUnsure(item, succeeded) },
    onPauseAutomation = { item -> controller.pauseInboxAutomation(item) },
    onOpenSession = { sid ->
        controller.openSession(sid)
        controller.navigate(AppRoute.CHAT)
    },
    onAskAbout = { draft -> controller.openChatAboutInboxItem(draft) },
    onStartRewind = { item -> controller.startInboxRewind(item) },
    onCopyText = { text ->
        callbacks.onCopyText(text)
        controller.showToast("Copied")
    },
)

@Immutable
data class AuraAppRootCallbacks(
    val qrScannerSlot: @Composable (onScanned: (String) -> Unit, onClose: () -> Unit) -> Unit,
    val onPickPhoto: () -> Unit,
    val onPickFile: () -> Unit,
    val onTakePhoto: () -> Unit = {},
    val onCopyText: (String) -> Unit,
    val onShareText: (String) -> Unit,
    val onSaveAttachment: (FileAttachmentRef) -> Unit = {},
    val onOpenAttachment: (FileAttachmentRef) -> Unit = {},
    val onShareAttachment: (FileAttachmentRef) -> Unit = {},
    val onRequestPushPermission: () -> Unit,
    val onUnlockAppBiometric: () -> Unit,
    val onStopVoicePlayback: () -> Unit,
    val onTalkStateChanged: (route: AppRoute, talk: TalkSessionState, prefs: TalkPreferences) -> Unit = { _, _, _ -> },
    val onRequestMicPermission: () -> Unit = {},
    val onRequestNodePermission: (String) -> Unit = {},
    val onRequestTalkCameraPermission: () -> Unit = {},
    val onRequestTalkScreenShare: () -> Unit = {},
    val onStopTalkScreenShare: () -> Unit = {},
    val talkCameraPreviewSlot: @Composable (useFrontCamera: Boolean, onFrame: (ByteArray, Int, Int, Byte) -> Unit) -> Unit = { _, _ -> },
    val onOpenAppSettings: () -> Unit = {},
    val onOpenExternalUrl: (String) -> Unit = {},
    val onDismissCrashReport: () -> Unit = {},
)

@Composable
fun AuraAppRoot(
    controller: AuraAppController,
    callbacks: AuraAppRootCallbacks,
    appVersion: String = "0.2.0",
    initialCrashReport: String? = null,
) {
    val state by controller.state.collectAsState()
    val scope = rememberCoroutineScope()
    val drawerState = rememberDrawerState(DrawerValue.Closed)

    var showPersonaSheet by remember { mutableStateOf(false) }
    var showAttachSheet by remember { mutableStateOf(false) }
    var showSkillSheet by remember { mutableStateOf(false) }
    var showSignOutConfirm by remember { mutableStateOf(false) }
    var renamingSession by remember { mutableStateOf<SessionSummary?>(null) }
    var actionsSession by remember { mutableStateOf<SessionSummary?>(null) }
    var movingSession by remember { mutableStateOf<SessionSummary?>(null) }
    var deletingSession by remember { mutableStateOf<SessionSummary?>(null) }
    var lightboxArtifactId by remember { mutableStateOf<String?>(null) }
    var crashReport by remember(initialCrashReport) { mutableStateOf(initialCrashReport) }

    val cascadeSession = remember(state.pendingCascadeDeleteSessionId, state.sessions) {
        val id = state.pendingCascadeDeleteSessionId ?: return@remember null
        state.sessions.firstOrNull { it.id == id } ?: SessionSummary(id = id, title = id)
    }
    var lastToastText by remember { mutableStateOf("") }
    var lastToastIsError by remember { mutableStateOf(false) }
    if (state.toastMessage != null) {
        lastToastText = state.toastMessage.orEmpty()
        lastToastIsError = state.toastIsError
    }
    val sessionCanvasPanels = remember(state.canvasPanels, state.activeSessionId) {
        panelsForSession(state.canvasPanels, state.activeSessionId)
    }
    val canvasSheetPanels = remember(state.canvasPanels, sessionCanvasPanels, state.inspectingCanvasPanelId) {
        val targetId = state.inspectingCanvasPanelId
        if (targetId != null && sessionCanvasPanels.none { it.id == targetId }) {
            sortCanvasPanels(state.canvasPanels)
        } else {
            sessionCanvasPanels.ifEmpty { sortCanvasPanels(state.canvasPanels) }
        }
    }
    val activeCanvasPanel = remember(canvasSheetPanels, state.inspectingCanvasPanelId) {
        val targetId = state.inspectingCanvasPanelId ?: return@remember null
        canvasSheetPanels.firstOrNull { it.id == targetId } ?: canvasSheetPanels.firstOrNull()
    }

    LaunchedEffect(
        state.route,
        state.talk.active,
        state.talk.phase,
        state.talk.muted,
        state.talk.standby,
        state.talk.effectiveStt,
        state.talk.deviceTtsSpeaking,
        state.talkPreferences.language,
        state.talkPreferences.bargeInEnabled,
        state.talkPreferences.wakeWordEnabled,
    ) {
        callbacks.onTalkStateChanged(state.route, state.talk, state.talkPreferences)
    }

    LaunchedEffect(state.talk.active, state.talk.visionSource) {
        if (!state.talk.active || state.talk.visionSource != dev.aura.mobile.protocol.TalkVisionSource.SCREEN) {
            callbacks.onStopTalkScreenShare()
        }
    }

    LaunchedEffect(state.toastMessage, state.toastIsError) {
        if (state.toastMessage != null) {
            delay(if (state.toastIsError) 4_500L else 2_400L)
            controller.clearToast()
        }
    }

    val canHandleBack = !state.appLocked && (
        lightboxArtifactId != null ||
            crashReport != null ||
            state.pendingCascadeDeleteSessionId != null ||
            deletingSession != null ||
            movingSession != null ||
            actionsSession != null ||
            renamingSession != null ||
            state.addProjectSheet.visible ||
            showAttachSheet ||
            showSkillSheet ||
            showPersonaSheet ||
            showSignOutConfirm ||
            state.confirmingOperation != null ||
            state.operationDetailSheet != null ||
            state.addNodeWizard.visible ||
            state.linkWebSessionSheet.visible ||
            state.showPairedDevicesSheet ||
            state.activity.detail != null ||
            state.rewindSheet != null ||
            state.inspectingApproval != null ||
            state.inspectingCanvasPanelId != null ||
            state.fiduciaryCenter.inspectingReceipt != null ||
            state.fiduciaryCenter.showEstateCheckinSheet ||
            state.operationsHub.memorySovereign.inspectingPlaybook != null ||
            state.inbox.rewindPreview != null ||
            state.team.diffSheet != null ||
            drawerState.isOpen ||
            state.route == AppRoute.SETTINGS ||
            state.route == AppRoute.PROJECTS ||
            state.route == AppRoute.CONFIG_CONTROL ||
            state.route == AppRoute.DEVICES_AND_NODES ||
            state.route == AppRoute.SETUP_WIZARD ||
            state.route == AppRoute.WORKSPACE_HUB ||
            state.route == AppRoute.INBOX ||
            state.route == AppRoute.TEAM ||
            state.route == AppRoute.OPERATIONS ||
            state.route == AppRoute.PLUGINS_HUB ||
            state.route == AppRoute.ACTIVE_NODES ||
            state.route == AppRoute.ASTRAL_REMOTE ||
            state.route == AppRoute.INTEGRATIONS ||
            state.route == AppRoute.REVIEWER_SAFETY ||
            state.route == AppRoute.HEALTH_EVOLUTION ||
            state.route == AppRoute.SMART_HOME ||
            state.route == AppRoute.FIDUCIARY_CENTER ||
            state.route == AppRoute.AMBIENT_FLEET ||
            state.route == AppRoute.PRIVACY_EDGE ||
            state.route == AppRoute.MESH_SYNC ||
            state.route == AppRoute.SERVER_UPDATES ||
            state.route == AppRoute.DEVICE_CAPABILITIES ||
            state.route == AppRoute.DEVICE_ACTIVITY_LOG ||
            state.route == AppRoute.VOICE
        )

    PlatformBackHandler(enabled = canHandleBack) {
        when {
            lightboxArtifactId != null -> lightboxArtifactId = null
            crashReport != null -> {
                crashReport = null
                callbacks.onDismissCrashReport()
            }
            state.pendingCascadeDeleteSessionId != null -> controller.dismissCascadeDeletePrompt()
            deletingSession != null -> deletingSession = null
            movingSession != null -> movingSession = null
            actionsSession != null -> actionsSession = null
            renamingSession != null -> renamingSession = null
            state.addProjectSheet.visible -> controller.dismissAddProjectSheet()
            showAttachSheet -> showAttachSheet = false
            showSkillSheet -> showSkillSheet = false
            showPersonaSheet -> showPersonaSheet = false
            showSignOutConfirm -> showSignOutConfirm = false
            state.confirmingOperation != null -> controller.dismissOperationConfirm()
            state.operationDetailSheet != null -> controller.dismissOperationDetail()
            state.addNodeWizard.visible -> controller.dismissAddNodeWizard()
            state.linkWebSessionSheet.visible -> controller.dismissLinkWebSessionSheet()
            state.showPairedDevicesSheet -> controller.dismissPairedDevicesSheet()
            state.activity.detail != null -> controller.dismissRunDetail()
            state.rewindSheet != null -> controller.dismissRewindSheet()
            state.inspectingApproval != null -> controller.dismissApprovalSheet()
            state.inspectingCanvasPanelId != null -> controller.dismissCanvasSheet()
            state.fiduciaryCenter.inspectingReceipt != null -> controller.dismissReceiptSheet()
            state.fiduciaryCenter.showEstateCheckinSheet -> controller.dismissEstateCheckinSheet()
            state.operationsHub.memorySovereign.inspectingPlaybook != null -> controller.dismissPlaybookSheet()
            state.inbox.rewindPreview != null -> controller.dismissInboxRewindPreview()
            state.team.diffSheet != null -> controller.dismissTeamDiffSheet()
            drawerState.isOpen -> scope.launch { drawerState.close() }
            state.route == AppRoute.TEAM && state.team.selectedTask != null -> {
                controller.clearSelectedTeamTask()
            }
            state.route == AppRoute.VOICE -> {
                callbacks.onStopVoicePlayback()
                callbacks.onStopTalkScreenShare()
                controller.endTalkMode()
            }
            state.route == AppRoute.SETUP_WIZARD -> {
                controller.navigateSetupStepBack()
            }
            else -> {
                controller.navigateBack()
            }
        }
    }

    AuraTheme(palette = state.palette, themeMode = state.themeMode) {
        val c = LocalAuraColors.current
        PlatformSystemBarEffect(isDark = c.isDark)

        Box(modifier = Modifier.fillMaxSize().background(c.bg)) {
            val upgradeState = state.clientUpgradeRequired
            val serverCaps = state.serverCapabilities
            if (state.appLocked) {
                AppLockOverlay(onUnlock = callbacks.onUnlockAppBiometric)
            } else if (upgradeState != null) {
                UpdateAuraAppBlockingScreen(
                    upgradeState = upgradeState,
                    onOpenDownloadUrl = { url -> callbacks.onOpenExternalUrl(url) },
                    onCopyDownloadUrl = { url ->
                        callbacks.onCopyText(url)
                        controller.showToast("Update link copied")
                    },
                    onRetryConnection = { controller.retryAfterCompatibilityBlock() },
                )
            } else if (state.isServerApiTooOld && serverCaps != null) {
                val hasConfigAdmin = state.paired?.capabilities?.contains("config_admin") == true
                UpgradeServerBlockingScreen(
                    capabilities = serverCaps,
                    serverUpdate = state.serverUpdate,
                    hasConfigAdmin = hasConfigAdmin,
                    callbacks = UpgradeServerScreenCallbacks(
                        onCheckForUpdate = { controller.refreshServerUpdateState(refresh = true) },
                        onUpdateServerNow = { controller.applyServerUpdate() },
                        onCopyCommand = { cmd ->
                            callbacks.onCopyText(cmd)
                            controller.showToast("Command copied")
                        },
                        onRetryConnection = { controller.retryAfterCompatibilityBlock() },
                    ),
                )
            } else {
                Column(modifier = Modifier.fillMaxSize()) {
                    GlobalSovereignSafetyBanners(
                        halted = state.fiduciaryCenter.constitution.halted,
                        haltEventId = state.fiduciaryCenter.constitution.haltEventId,
                        estateChallengePending = state.fiduciaryCenter.constitution.estate?.deadManState == "challenge_pending",
                        blindRelayActive = state.meshSync.transportMode == dev.aura.mobile.mesh.MeshTransportMode.BLIND_RELAY_STANDBY,
                        onBiometricResume = { controller.requestBiometricResume() },
                        onEstateCheckin = {
                            controller.openFiduciaryCenter(
                                tab = dev.aura.mobile.ui.state.FiduciaryTab.ESTATE,
                                openCheckinSheet = true,
                                returnTo = state.route.takeIf { it != AppRoute.FIDUCIARY_CENTER },
                            )
                        },
                        onOpenMesh = {
                            controller.openMeshSync(
                                returnTo = state.route.takeIf { it != AppRoute.MESH_SYNC },
                            )
                        },
                    )
                    val reducedMotion = rememberReducedMotionEnabled()
                    AnimatedContent(
                        targetState = state.route,
                        modifier = Modifier.weight(1f),
                        transitionSpec = {
                            if (reducedMotion) {
                                fadeIn(tween(120)).togetherWith(fadeOut(tween(100)))
                            } else {
                                val animSpec = tween<androidx.compose.ui.unit.IntOffset>(240, easing = FastOutSlowInEasing)
                                when {
                                    targetState == AppRoute.VOICE -> {
                                        (fadeIn(tween(200)) + slideInVertically(animSpec) { it / 8 })
                                            .togetherWith(fadeOut(tween(150)))
                                    }
                                    initialState == AppRoute.VOICE -> {
                                        fadeIn(tween(180))
                                            .togetherWith(fadeOut(tween(170)) + slideOutVertically(animSpec) { it / 8 })
                                    }
                                    (initialState == AppRoute.CHAT && isHorizontalSubRoute(targetState)) ||
                                        (initialState == AppRoute.WORKSPACE_HUB && targetState == AppRoute.TEAM) -> {
                                        (fadeIn(tween(200)) + slideInHorizontally(animSpec) { it / 10 })
                                            .togetherWith(fadeOut(tween(150)) + slideOutHorizontally(animSpec) { -it / 14 })
                                    }
                                    (isHorizontalSubRoute(initialState) && targetState == AppRoute.CHAT) ||
                                        (initialState == AppRoute.TEAM && targetState == AppRoute.WORKSPACE_HUB) -> {
                                        (fadeIn(tween(200)) + slideInHorizontally(animSpec) { -it / 10 })
                                            .togetherWith(fadeOut(tween(150)) + slideOutHorizontally(animSpec) { it / 14 })
                                    }
                                    else -> {
                                        fadeIn(tween(180)).togetherWith(fadeOut(tween(140)))
                                    }
                                }
                            }
                        },
                        label = "aura-route-transition",
                    ) { route ->
                    AuraRouteScreenContent(
                        route = route,
                        state = state,
                        controller = controller,
                        callbacks = callbacks,
                        appVersion = appVersion,
                        drawerState = drawerState,
                        onOpenPersonaSheet = { showPersonaSheet = true },
                        onOpenAttachSheet = { showAttachSheet = true },
                        onOpenSkillSheet = {
                            showSkillSheet = true
                            controller.loadAvailableSkills()
                        },
                        onRequestSignOut = { showSignOutConfirm = true },
                        onSelectSessionActions = { actionsSession = it },
                        onOpenImageLightbox = { artifactId ->
                            controller.loadAttachmentPreview(artifactId)
                            lightboxArtifactId = artifactId
                        },
                    )
                }
            }

            if (state.nodeUiState.visibleUse.active) {
                VisibleUseBanner(
                    visibleUse = state.nodeUiState.visibleUse,
                    modifier = Modifier
                        .align(Alignment.TopCenter)
                        .padding(top = 48.dp),
                )
            }

            AuraModalBottomSheet(
                visible = state.addProjectSheet.visible,
                onDismiss = { controller.dismissAddProjectSheet() },
            ) {
                AddProjectSheetContent(
                    sheet = state.addProjectSheet,
                    personas = state.personas.filter { it.enabled },
                    nodeTargets = state.nodeTargets,
                    callbacks = AddProjectSheetCallbacks(
                        onUpdateSheet = { transform -> controller.updateAddProjectSheet(transform) },
                        onValidateStationPath = { controller.validateDraftStationPath() },
                        onStageStationFolder = { controller.stageValidatedStationFolder() },
                        onStageNodeFolder = { devId, alias, ro, posture ->
                            controller.stageRemoteNodeFolder(devId, alias, ro, posture)
                        },
                        onRemoveDraftFolder = { controller.removeDraftFolder(it) },
                        onToggleDraftFolderReadOnly = { controller.toggleDraftFolderReadOnly(it) },
                        onSetDraftFolderPrimary = { controller.setDraftFolderPrimary(it) },
                        onApproveNodeFolder = { devId, alias -> controller.approveNodeWorkspace(devId, alias) },
                        onOpenPairNode = {
                            controller.dismissAddProjectSheet()
                            controller.openAddNodeWizard(AddNodeRoleOption.EXECUTOR)
                        },
                        onSubmit = { controller.submitAddProjectSheet() },
                        onDismiss = { controller.dismissAddProjectSheet() },
                    ),
                )
            }

            AuraModalBottomSheet(
                visible = state.addNodeWizard.visible,
                onDismiss = { controller.dismissAddNodeWizard() },
            ) {
                AddNodeWizardSheet(
                    state = state.addNodeWizard,
                    onSelectRole = { controller.selectAddNodeRole(it) },
                    onUpdateSuggestedName = { controller.updateAddNodeSuggestedName(it) },
                    onGenerateCode = { controller.issueNodePairCode() },
                    onCopyText = { text ->
                        callbacks.onCopyText(text)
                        controller.showToast("Copied")
                    },
                    onDismiss = { controller.dismissAddNodeWizard() },
                )
            }

            AuraModalBottomSheet(
                visible = state.linkWebSessionSheet.visible,
                onDismiss = { controller.dismissLinkWebSessionSheet() },
            ) {
                LinkWebSessionSheet(
                    state = state.linkWebSessionSheet,
                    callbacks = LinkWebSessionCallbacks(
                        qrScannerSlot = callbacks.qrScannerSlot,
                        onUpdateUriInput = { controller.updateLinkWebSessionUriInput(it) },
                        onSubmitQrUri = { controller.handleWebLoginQrInput(it) },
                        onSelectChoice = { controller.approveWebQrLogin(it) },
                        onReject = { controller.rejectWebQrLogin() },
                        onScanAgain = { controller.resetLinkWebSessionToScan() },
                        onShowSignedInDevices = {
                            controller.dismissLinkWebSessionSheet()
                            controller.openDevicesAndNodes(
                                tab = DevicesAndNodesTab.ALL_NODES,
                                returnTo = if (state.route == AppRoute.DEVICES_AND_NODES) AppRoute.SETTINGS else state.route,
                            )
                        },
                        onDismiss = { controller.dismissLinkWebSessionSheet() },
                    ),
                )
            }

            AuraModalBottomSheet(
                visible = state.showPairedDevicesSheet,
                onDismiss = { controller.dismissPairedDevicesSheet() },
            ) {
                PairedDevicesSheet(
                    state = state.pairedDevices,
                    currentDeviceId = state.paired?.deviceId,
                    onDismiss = { controller.dismissPairedDevicesSheet() },
                    onRefresh = { controller.refreshPairedDevices() },
                    onRename = { id, name -> controller.renamePairedDevice(id, name) },
                    onRevoke = { id -> controller.revokePairedDevice(id) },
                    onGrantCapabilities = { id, csv -> controller.grantPairedDeviceCapabilities(id, csv) },
                )
            }

            SkillPickerSheet(
                visible = showSkillSheet,
                skills = state.availableSkills,
                selectedSkill = state.selectedSkill,
                loading = state.skillsLoading,
                onSelect = { controller.selectSkill(it) },
                onDismiss = { showSkillSheet = false },
            )

            AuraModalBottomSheet(
                visible = state.inspectingCanvasPanelId != null &&
                    state.confirmingOperation == null &&
                    state.inspectingApproval == null,
                onDismiss = { controller.dismissCanvasSheet() },
            ) {
                val panel = activeCanvasPanel
                if (panel != null) {
                    CanvasInspectorSheetContent(
                        panel = panel,
                        tabs = canvasSheetPanels,
                        personas = state.personas,
                        busy = state.canvasBusyPanelId == panel.id,
                        onSelectTab = { panelId -> controller.openCanvasPanel(panelId) },
                        onToggleChecklist = { checklistId, itemId, checked ->
                            controller.toggleCanvasChecklist(panel.id, checklistId, itemId, checked)
                        },
                        onTriggerPrompt = { buttonId ->
                            controller.triggerCanvasPromptButton(panel.id, buttonId)
                        },
                        onInteract = { panelVersion, actionId, payload, bridgeNonce ->
                            controller.interactCanvasPanel(panel.id, panelVersion, actionId, payload, bridgeNonce)
                        },
                        onDismissPanel = { controller.dismissCanvasPanel(panel.id) },
                        onCloseSheet = { controller.dismissCanvasSheet() },
                        onCopyText = { text ->
                            callbacks.onCopyText(text)
                            controller.showToast("Copied")
                        },
                    )
                } else {
                    CanvasEmptySheetContent(
                        onOpenChat = {
                            controller.dismissCanvasSheet()
                            controller.navigate(AppRoute.CHAT)
                        },
                    )
                }
            }
            }

            OperationConfirmSheet(
                sheet = state.confirmingOperation,
                onConfirm = { controller.confirmOperationWithBiometrics() },
                onDismiss = { controller.dismissOperationConfirm() },
            )

            OperationDetailSheet(
                sheet = state.operationDetailSheet,
                onCopy = { text ->
                    callbacks.onCopyText(text)
                    controller.showToast("Copied")
                },
                onDismiss = { controller.dismissOperationDetail() },
            )

            AuraModalBottomSheet(
                visible = state.inspectingApproval != null,
                onDismiss = { controller.dismissApprovalSheet() },
            ) {
                val card = state.inspectingApproval
                if (card != null) {
                    ApprovalDetailSheet(
                        card = card,
                        busy = state.approvalBusy,
                        loadError = state.inspectingApprovalLoadError,
                        onRetryLoad = { controller.inspectApproval(card.tokenId) },
                        onDismiss = { controller.dismissApprovalSheet() },
                        onApprove = { action -> controller.approveInspecting(action) },
                        onReject = { controller.rejectInspecting() },
                        onCopyText = { text ->
                            callbacks.onCopyText(text)
                            controller.showToast("Copied")
                        },
                    )
                }
            }

            AuraModalBottomSheet(
                visible = showSignOutConfirm,
                onDismiss = { showSignOutConfirm = false },
            ) {
                ConfirmSignOutSheetContent(
                    onCancel = { showSignOutConfirm = false },
                    onConfirmSignOut = {
                        showSignOutConfirm = false
                        controller.handleRevoked()
                    },
                )
            }

            AuraModalBottomSheet(
                visible = showPersonaSheet,
                onDismiss = { showPersonaSheet = false },
            ) {
                val chatPersonas = remember(state.personas, state.activePersona, state.sessions) {
                    visibleChatPersonas(state.personas, state.activePersona, state.sessions)
                }
                PersonaPickerSheetContent(
                    visible = showPersonaSheet,
                    personas = chatPersonas,
                    activePersona = state.activePersona,
                    recentPersonaIds = state.recentPersonaIds,
                    onPick = { p ->
                        showPersonaSheet = false
                        controller.switchPersona(p)
                    },
                )
            }

            AuraModalBottomSheet(
                visible = state.activity.detail != null,
                onDismiss = { controller.dismissRunDetail() },
            ) {
                val detail = state.activity.detail
                if (detail != null) {
                    val pendingCl = resolvePendingClarification(
                        clarifications = state.activity.pendingStaffClarifications,
                        run = detail.run,
                    )
                    val linkedApproval = resolveLinkedApproval(
                        approvals = state.approvals,
                        run = detail.run,
                    )
                    val sheetCallbacks = remember(controller, callbacks, detail.run.kind, detail.run.id) {
                        RunDetailSheetCallbacks(
                            onSelectTab = { controller.selectRunDetailTab(it) },
                            onSelectHarvestStrategy = { controller.selectHarvestStrategy(it) },
                            onCopyDiagnostics = { bundle ->
                                callbacks.onCopyText(bundle)
                                controller.showToast("Diagnostics copied")
                            },
                            onRetry = { run, higherBudget -> controller.retryFailedRun(run, higherBudget) },
                            onCancelRun = { run -> controller.cancelActivityRun(run.kind, run.id) },
                            onCancelWorker = { runId, workerName -> controller.cancelActivityRun("center", runId, worker = workerName) },
                            onSteerCommandRun = { runId, msg, target -> controller.steerCommandRun(runId, msg, target) },
                            onSteerDelegation = { childId, msg, interrupt -> controller.steerDelegatedRun(childId, msg, interrupt) },
                            onSelectSteerTarget = { target, switchToBoard -> controller.selectSteerTarget(target, switchToBoard) },
                            onOpenWorkerDetail = { parent, worker -> controller.openWorkerDetail(parent, worker) },
                            onBackToParentRun = { controller.backToParentRun() },
                            onAnswerClarification = { tokenId, answer, onSuccess ->
                                controller.answerStaffClarification(tokenId, answer, onSuccess)
                            },
                            onReviewApproval = { tokenId ->
                                controller.dismissRunDetail()
                                if (tokenId.isNotBlank()) {
                                    controller.inspectApproval(tokenId)
                                } else {
                                    controller.navigate(AppRoute.INBOX)
                                }
                            },
                            onRequestMerge = { childId, strategy -> controller.requestMergeWorktree(childId, strategy) },
                            onRequestDiscard = { childId -> controller.requestDiscardWorktree(childId) },
                            onOpenParentSession = { sid ->
                                controller.dismissRunDetail()
                                controller.openSession(sid)
                                controller.navigate(AppRoute.CHAT)
                            },
                            onRefreshTrace = { controller.refreshRunTrace(detail.run.kind, detail.run.id) },
                            onDismissActionMessage = { controller.clearRunDetailActionMessage() },
                            onDismiss = { controller.dismissRunDetail() },
                        )
                    }
                    RunDetailSheetContent(
                        detail = detail,
                        pendingClarification = pendingCl,
                        linkedApproval = linkedApproval,
                        offline = state.connectionState == RealtimeConnectionState.DISCONNECTED,
                        callbacks = sheetCallbacks,
                    )
                }
            }

            TeamDiffSheet(
                sheet = state.team.diffSheet,
                onDismiss = { controller.dismissTeamDiffSheet() },
                onCopyDiff = { text ->
                    callbacks.onCopyText(text)
                    controller.showToast("Copied")
                },
            )

            AuraModalBottomSheet(
                visible = state.rewindSheet != null,
                onDismiss = { controller.dismissRewindSheet() },
            ) {
                val rewind = state.rewindSheet
                if (rewind != null) {
                    RewindSheetContent(
                        sheet = rewind,
                        onSelectCheckpoint = { cpId -> controller.selectRewindCheckpoint(cpId) },
                        onSelectMode = { mode -> controller.selectRewindMode(mode) },
                        onConfirmRewind = { controller.confirmRewindWithBiometrics() },
                    )
                }
            }

            AuraModalBottomSheet(
                visible = showAttachSheet,
                onDismiss = { showAttachSheet = false },
            ) {
                AttachSheetContent(
                    onPick = { key ->
                        showAttachSheet = false
                        when (key) {
                            "camera" -> callbacks.onTakePhoto()
                            "photo" -> callbacks.onPickPhoto()
                            "file" -> callbacks.onPickFile()
                            "voice" -> controller.enterTalkMode()
                        }
                    },
                )
            }

            AuraModalBottomSheet(
                visible = actionsSession != null,
                onDismiss = { actionsSession = null },
            ) {
                val session = actionsSession
                if (session != null) {
                    SessionActionsSheetContent(
                        session = session,
                        onMoveToProject = {
                            actionsSession = null
                            movingSession = session
                        },
                        onRename = {
                            actionsSession = null
                            renamingSession = session
                        },
                        onFork = {
                            actionsSession = null
                            scope.launch { drawerState.close() }
                            controller.forkSession(session.id)
                        },
                        onDelete = {
                            actionsSession = null
                            deletingSession = session
                        },
                    )
                }
            }

            AuraModalBottomSheet(
                visible = movingSession != null,
                onDismiss = { movingSession = null },
            ) {
                val session = movingSession
                if (session != null) {
                    MoveSessionToProjectSheetContent(
                        session = session,
                        projects = state.projects,
                        onSelectProject = { pid ->
                            movingSession = null
                            controller.moveSessionToProject(session.id, pid)
                        },
                        onCreateProject = {
                            movingSession = null
                            controller.openAddProjectSheet()
                        },
                    )
                }
            }

            AuraModalBottomSheet(
                visible = deletingSession != null,
                onDismiss = { deletingSession = null },
            ) {
                val session = deletingSession
                if (session != null) {
                    ConfirmDeleteSessionSheetContent(
                        title = "Delete session?",
                        body = "This permanently removes \"${session.title.ifBlank { session.id }}\" and its messages across your devices.",
                        confirmLabel = "Delete",
                        onCancel = { deletingSession = null },
                        onConfirm = {
                            deletingSession = null
                            controller.deleteSession(session.id, cascadeForks = false)
                        },
                    )
                }
            }

            AuraModalBottomSheet(
                visible = state.pendingCascadeDeleteSessionId != null,
                onDismiss = { controller.dismissCascadeDeletePrompt() },
            ) {
                val session = cascadeSession
                if (session != null) {
                    ConfirmDeleteSessionSheetContent(
                        title = "Session has forked chats",
                        body = "Other sessions were forked from \"${session.title.ifBlank { session.id }}\". Delete this session and all of its forked chats?",
                        confirmLabel = "Delete session and forked chats",
                        onCancel = { controller.dismissCascadeDeletePrompt() },
                        onConfirm = {
                            controller.deleteSession(session.id, cascadeForks = true)
                        },
                    )
                }
            }

            val activeLightboxId = lightboxArtifactId
            if (activeLightboxId != null) {
                val imageRef = FileAttachmentRef(
                    artifactId = activeLightboxId,
                    filename = "image_${activeLightboxId.take(10)}.jpg",
                    mediaType = "image/jpeg",
                    sizeBytes = state.attachmentPreviews[activeLightboxId]?.size?.toLong() ?: 0L,
                )
                ImageLightboxOverlay(
                    artifactId = activeLightboxId,
                    bytes = state.attachmentPreviews[activeLightboxId],
                    onDismiss = { lightboxArtifactId = null },
                    onSave = { callbacks.onSaveAttachment(imageRef) },
                    onShare = { callbacks.onShareAttachment(imageRef) },
                )
            }

            AuraModalBottomSheet(
                visible = renamingSession != null,
                onDismiss = { renamingSession = null },
            ) {
                val session = renamingSession
                if (session != null) {
                    RenameSessionSheetContent(
                        session = session,
                        onDismiss = { renamingSession = null },
                        onSave = { newTitle ->
                            renamingSession = null
                            controller.renameSession(session.id, newTitle)
                        },
                    )
                }
            }

            AuraModalBottomSheet(
                visible = crashReport != null,
                onDismiss = {
                    crashReport = null
                    callbacks.onDismissCrashReport()
                },
            ) {
                val report = crashReport
                if (report != null) {
                    CrashReportSheetContent(
                        report = report,
                        onCopy = {
                            callbacks.onCopyText(report)
                            controller.showToast("Crash log copied")
                        },
                        onDismiss = {
                            crashReport = null
                            callbacks.onDismissCrashReport()
                        },
                    )
                }
            }

            var snackbarDragX by remember(state.toastMessage) { mutableFloatStateOf(0f) }
            val bottomOffset = if (state.route == AppRoute.CHAT && !state.isReadOnlyCrossChannel) 82.dp else 20.dp
            AnimatedVisibility(
                visible = state.toastMessage != null,
                modifier = Modifier
                    .align(Alignment.BottomCenter)
                    .windowInsetsPadding(WindowInsets.ime.union(WindowInsets.navigationBars))
                    .padding(start = 16.dp, end = 16.dp, bottom = bottomOffset),
                enter = fadeIn(tween(180)) + slideInVertically(tween(220)) { it / 2 },
                exit = fadeOut(tween(160)) + slideOutVertically(tween(180)) { it / 2 },
            ) {
                Box(
                    modifier = Modifier
                        .offset { IntOffset(snackbarDragX.roundToInt(), 0) }
                        .pointerInput(state.toastMessage) {
                            detectHorizontalDragGestures(
                                onDragEnd = {
                                    if (abs(snackbarDragX) > 120f) {
                                        controller.clearToast()
                                    } else {
                                        snackbarDragX = 0f
                                    }
                                },
                                onDragCancel = { snackbarDragX = 0f },
                                onHorizontalDrag = { _, dragAmount ->
                                    snackbarDragX += dragAmount
                                },
                            )
                        },
                ) {
                    Snackbar(
                        shape = RoundedCornerShape(AuraRadius.Md),
                        containerColor = if (lastToastIsError) c.surface2 else c.primaryBg,
                        contentColor = if (lastToastIsError) c.ink else c.primaryFg,
                        modifier = if (lastToastIsError) {
                            Modifier.border(1.dp, c.danger, RoundedCornerShape(AuraRadius.Md))
                        } else {
                            Modifier
                        },
                    ) {
                        Row(
                            verticalAlignment = Alignment.CenterVertically,
                            horizontalArrangement = Arrangement.spacedBy(8.dp),
                        ) {
                            if (lastToastIsError) {
                                Icon(
                                    imageVector = AuraIcons.AlertTriangle,
                                    contentDescription = "Error",
                                    tint = c.danger,
                                    modifier = Modifier.size(16.dp),
                                )
                            }
                            Text(
                                text = lastToastText,
                                style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.Medium),
                                color = if (lastToastIsError) c.ink else c.primaryFg,
                            )
                        }
                    }
                }
            }
        }
    }
}

@Composable
private fun AuraRouteScreenContent(
    route: AppRoute,
    state: AuraUiState,
    controller: AuraAppController,
    callbacks: AuraAppRootCallbacks,
    appVersion: String,
    drawerState: androidx.compose.material3.DrawerState,
    onOpenPersonaSheet: () -> Unit,
    onOpenAttachSheet: () -> Unit,
    onOpenSkillSheet: () -> Unit,
    onRequestSignOut: () -> Unit,
    onSelectSessionActions: (SessionSummary) -> Unit,
    onOpenImageLightbox: (String) -> Unit,
) {
    when (route) {
        AppRoute.LOADING,
        AppRoute.ONBOARDING,
        AppRoute.SIGNED_OUT_REVOKED,
        AppRoute.INBOX,
        AppRoute.TEAM,
        AppRoute.VOICE,
        AppRoute.WORKSPACE_HUB,
        -> AuraCoreRouteScreen(
            route = route,
            state = state,
            controller = controller,
            callbacks = callbacks,
        )

        AppRoute.OPERATIONS,
        AppRoute.PLUGINS_HUB,
        AppRoute.INTEGRATIONS,
        AppRoute.REVIEWER_SAFETY,
        AppRoute.HEALTH_EVOLUTION,
        AppRoute.SMART_HOME,
        AppRoute.FIDUCIARY_CENTER,
        -> AuraOperationsAndSafetyRouteScreen(
            route = route,
            state = state,
            controller = controller,
            callbacks = callbacks,
        )

        AppRoute.SETTINGS,
        AppRoute.PROJECTS,
        AppRoute.SETUP_WIZARD,
        AppRoute.CONFIG_CONTROL,
        AppRoute.SERVER_UPDATES,
        -> AuraSettingsAndConfigRouteScreen(
            route = route,
            state = state,
            controller = controller,
            callbacks = callbacks,
            appVersion = appVersion,
            onRequestSignOut = onRequestSignOut,
        )

        AppRoute.DEVICES_AND_NODES,
        AppRoute.DEVICE_CAPABILITIES,
        AppRoute.DEVICE_ACTIVITY_LOG,
        AppRoute.ACTIVE_NODES,
        AppRoute.ASTRAL_REMOTE,
        AppRoute.AMBIENT_FLEET,
        AppRoute.PRIVACY_EDGE,
        AppRoute.MESH_SYNC,
        -> AuraNodesAndEdgeRouteScreen(
            route = route,
            state = state,
            controller = controller,
            callbacks = callbacks,
        )

        AppRoute.CHAT -> AuraChatRouteScreen(
            state = state,
            controller = controller,
            callbacks = callbacks,
            drawerState = drawerState,
            onOpenPersonaSheet = onOpenPersonaSheet,
            onOpenAttachSheet = onOpenAttachSheet,
            onOpenSkillSheet = onOpenSkillSheet,
            onSelectSessionActions = onSelectSessionActions,
            onOpenImageLightbox = onOpenImageLightbox,
        )
    }
}

@Composable
private fun AuraCoreRouteScreen(
    route: AppRoute,
    state: AuraUiState,
    controller: AuraAppController,
    callbacks: AuraAppRootCallbacks,
) {
    val c = LocalAuraColors.current
    when (route) {
        AppRoute.LOADING -> {
            Box(modifier = Modifier.fillMaxSize(), contentAlignment = Alignment.Center) {
                Column(
                    horizontalAlignment = Alignment.CenterHorizontally,
                    verticalArrangement = Arrangement.spacedBy(12.dp),
                ) {
                    AuraBrandMark(size = 56.dp)
                    Text("Aura", style = MaterialTheme.typography.headlineSmall, color = c.ink)
                }
            }
        }

        AppRoute.ONBOARDING -> {
            OnboardingScreen(
                state = state,
                qrScannerSlot = callbacks.qrScannerSlot,
                callbacks = OnboardingCallbacks(
                    onSubmitUri = { controller.verifyPairingUri(it) },
                    onCancelPairing = { controller.cancelPendingPairing() },
                    onTogglePasteLink = { controller.setPairingShowPasteLink(it) },
                    onNoAuraYet = { controller.openNoAuraYetState() },
                    onScanAgain = { controller.resetPairingScanState() },
                    onRetryPairing = { controller.retryPairingAction() },
                    onOpenAppSettings = callbacks.onOpenAppSettings,
                    onSendInstallLink = {
                        callbacks.onShareText("https://github.com/anggasct/aura/releases/latest")
                    },
                    onOpenUpdateUrl = callbacks.onOpenExternalUrl,
                    onRequestNotificationsAndFinish = {
                        callbacks.onRequestPushPermission()
                    },
                    onSkipNotificationsAndFinish = { controller.completeOnboarding() },
                    onTogglePairQuietHours = { controller.setPairNotifyQuietHoursChecked(it) },
                    onTogglePushLearnMore = { controller.togglePushLearnMore() },
                ),
            )
        }

        AppRoute.SIGNED_OUT_REVOKED -> {
            SignedOutRevokedScreen(
                serverName = state.disconnectedServerName,
                onPairAgain = {
                    controller.resetPairingScanState()
                    controller.navigate(AppRoute.ONBOARDING)
                },
            )
        }

        AppRoute.INBOX -> {
            val cardCallbacks = remember(controller, callbacks) {
                buildInboxItemCardCallbacks(controller, callbacks)
            }
            val inboxCallbacks = remember(controller, cardCallbacks) {
                InboxScreenCallbacks(
                    onBack = { controller.navigateBack() },
                    onCloseSingleItem = { controller.closeSingleInboxItem() },
                    onRetrySingleItem = { controller.retrySingleInboxItem() },
                    onSelectTab = { controller.selectInboxTab(it) },
                    onRefreshActiveTab = { controller.refreshInboxTab() },
                    onLoadMoreNeeds = { controller.loadMoreInboxNeeds() },
                    onLoadMoreUpdates = { controller.loadMoreInboxUpdates() },
                    onLoadMoreDone = { controller.loadMoreInboxDone() },
                    onToggleExpandNeedsItem = { controller.toggleInboxNeedsExpanded(it) },
                    onToggleExpandUpdate = { controller.toggleInboxUpdateExpanded(it) },
                    onMarkVisibleUpdatesSeen = { controller.markInboxUpdatesSeen(it) },
                    onMarkAllUpdatesRead = { controller.markAllInboxUpdatesRead() },
                    onRevokeStandingRule = { controller.revokeInboxStandingRule(it) },
                    onToggleReviewerDecisions = { controller.toggleInboxReviewerDecisions() },
                    onUpdateInsteadDraft = { controller.updateInsteadFollowUpDraft(it) },
                    onSendInsteadFollowUp = { controller.sendInsteadFollowUp() },
                    onDismissInsteadFollowUp = { controller.dismissInsteadFollowUp() },
                    onDismissUnsureFollowUp = { controller.dismissUnsureFollowUp() },
                    onDismissSettledNotice = { controller.dismissInboxSettledNotice() },
                    onConsumeFocusTarget = { controller.consumeInboxFocusTarget() },
                    onLoadAttachmentPreview = { controller.loadAttachmentPreview(it) },
                    onConfirmRewind = { controller.confirmInboxRewind() },
                    onRefreshRewindPreview = { controller.refreshInboxRewindPreview() },
                    onDismissRewindPreview = { controller.dismissInboxRewindPreview() },
                    onUndoRewind = { controller.undoInboxRewind() },
                    onOpenReviewerSafety = { controller.openReviewerSafety(returnTo = AppRoute.INBOX) },
                    cardCallbacks = cardCallbacks,
                )
            }
            InboxScreen(state = state, callbacks = inboxCallbacks)
        }

        AppRoute.TEAM -> {
            val teamCardCallbacks = remember(controller) { buildTeamWorkCardCallbacks(controller) }
            val teamCallbacks = remember(controller, callbacks, teamCardCallbacks) {
                TeamScreenCallbacks(
                    onBack = { controller.navigateBack() },
                    onReload = { controller.refreshTeamGroups() },
                    onStopEverything = { controller.stopAllTeamWork() },
                    onSelectTask = { groupId, position -> controller.selectTeamTask(groupId, position) },
                    onClearSelectedTask = { controller.clearSelectedTeamTask() },
                    onOpenChat = { sid -> controller.openSession(sid) },
                    onStartChat = {
                        controller.newSession()
                        controller.navigate(AppRoute.CHAT)
                    },
                    onOpenPersonas = {
                        controller.openConfigControl(ConfigSectionTab.PERSONAS_STAFF, returnTo = AppRoute.TEAM)
                    },
                    onToggleShowAllFinished = { controller.toggleShowAllFinishedTeam() },
                    onResetShowAllFinished = { controller.resetShowAllFinishedTeam() },
                    onStopTask = { group, task -> controller.stopTeamTask(group, task) },
                    onRetryTask = { group, task ->
                        val positions = if (group.state.equals("cancelled", ignoreCase = true)) null else listOf(task.position)
                        controller.retryTeamGroup(group, positions)
                    },
                    onMessageTask = { group, childId, message, interrupt ->
                        controller.messageTeamTask(group, childId, message, interrupt)
                    },
                    onCopyDiagnostics = { payload ->
                        callbacks.onCopyText(payload)
                        controller.showToast("Copied diagnostics")
                    },
                    cardCallbacks = teamCardCallbacks,
                )
            }
            TeamScreen(state = state, callbacks = teamCallbacks)
        }

        AppRoute.VOICE -> {
            VoiceOverlayScreen(
                state = state,
                micRmsFlow = controller.talkMicRmsFlow,
                playbackRmsFlow = controller.talkPlaybackRmsFlow,
                callbacks = VoiceOverlayCallbacks(
                    onToggleMute = { controller.toggleVoiceMute() },
                    onToggleStandby = { controller.toggleTalkStandby() },
                    onPrimaryTalkAction = {
                        val t = state.talk
                        if (t.isSpeaking || t.phase == TalkPhase.THINKING || t.phase == TalkPhase.WORKING || t.workRunning) {
                            callbacks.onStopVoicePlayback()
                        }
                        controller.handleTalkPrimaryAction()
                    },
                    onCancelTurn = {
                        callbacks.onStopVoicePlayback()
                        controller.triggerBargeIn(TalkBargeInAction.CANCEL_TURN)
                    },
                    onEndTalk = {
                        callbacks.onStopVoicePlayback()
                        callbacks.onStopTalkScreenShare()
                        controller.endTalkMode()
                    },
                    onInspectApproval = {
                        val hasOpen = state.approvals.any {
                            it.state == "opening" || it.state == "pending"
                        }
                        if (!hasOpen) {
                            callbacks.onStopVoicePlayback()
                        }
                        controller.openApprovalsFromTalk()
                    },
                    onInspectCanvas = { controller.openCanvasPanel() },
                    onSelectTalkMode = { mode -> controller.switchTalkMode(mode) },
                    onUpdateTalkPreferences = { transform -> controller.updateTalkPreferences(transform) },
                    onRequestMicPermission = callbacks.onRequestMicPermission,
                    onOpenAppSettings = callbacks.onOpenAppSettings,
                    onToggleCamera = {
                        callbacks.onStopTalkScreenShare()
                        val cameraLive = state.talk.visionSource == dev.aura.mobile.protocol.TalkVisionSource.CAMERA_BACK ||
                            state.talk.visionSource == dev.aura.mobile.protocol.TalkVisionSource.CAMERA_FRONT
                        if (cameraLive) {
                            controller.stopTalkVision()
                        } else {
                            callbacks.onRequestTalkCameraPermission()
                        }
                    },
                    onFlipCamera = { controller.flipTalkCamera() },
                    onToggleScreenShare = {
                        if (state.talk.visionSource == dev.aura.mobile.protocol.TalkVisionSource.SCREEN) {
                            callbacks.onStopTalkScreenShare()
                            controller.stopTalkVision()
                        } else {
                            callbacks.onRequestTalkScreenShare()
                        }
                    },
                    onStopVision = {
                        callbacks.onStopTalkScreenShare()
                        controller.stopTalkVision()
                    },
                    onCancelTalkWorker = { callId -> controller.cancelTalkWorker(callId) },
                    cameraPreviewSlot = callbacks.talkCameraPreviewSlot,
                    onVideoFrameCaptured = { bytes, w, h, flags ->
                        controller.onTalkVideoFrameCaptured(bytes, w, h, flags)
                    },
                ),
            )
        }

        AppRoute.WORKSPACE_HUB -> {
            WorkspaceHubScreen(
                state = buildWorkspaceHubState(state),
                onBack = { controller.navigate(AppRoute.CHAT) },
                onOpenApprovals = { controller.navigate(AppRoute.INBOX, returnTo = AppRoute.WORKSPACE_HUB) },
                onOpenLinkWebSession = { controller.openLinkWebSessionSheet() },
                onSelectModule = { module ->
                    when (module) {
                        WorkspaceModuleId.TEAM -> controller.openTeam(returnTo = AppRoute.WORKSPACE_HUB)
                        WorkspaceModuleId.PLUGINS_HUB -> controller.openPluginsHub(returnTo = AppRoute.WORKSPACE_HUB)
                        WorkspaceModuleId.LIVE_CANVAS -> {
                            controller.navigate(AppRoute.CHAT)
                            controller.openCanvasPanel()
                        }
                        WorkspaceModuleId.OPERATIONS_HUB -> controller.openOperationsHub()
                        WorkspaceModuleId.ACTIVE_NODES -> controller.openActiveNodes(returnTo = AppRoute.WORKSPACE_HUB)
                        WorkspaceModuleId.ASTRAL_REMOTE -> controller.openAstralRemote(returnTo = AppRoute.WORKSPACE_HUB)
                        WorkspaceModuleId.SMART_HOME -> controller.openSmartHome()
                        WorkspaceModuleId.HEALTH_EVOLUTION -> controller.openHealthEvolution()
                    }
                },
            )
        }

        else -> Unit
    }
}

@Composable
private fun AuraOperationsAndSafetyRouteScreen(
    route: AppRoute,
    state: AuraUiState,
    controller: AuraAppController,
    callbacks: AuraAppRootCallbacks,
) {
    when (route) {
        AppRoute.OPERATIONS -> {
            OperationsHubScreen(
                state = state.operationsHub,
                callbacks = OperationsHubCallbacks(
                    onBack = { controller.navigateBack() },
                    onSelectTab = { controller.selectOperationsTab(it) },
                    onRefresh = { controller.refreshOperationsHub() },
                    onReplyHandoff = { id, msg, onSuccess -> controller.replyHandoff(id, msg, onSuccess) },
                    onReleaseHandoff = { controller.releaseHandoff(it) },
                    onInspectWorkflowRun = { controller.inspectWorkflowRun(it) },
                    onApproveWorkflowRun = { runId, step -> controller.approveWorkflowRun(runId, step) },
                    onCancelWorkflowRun = { controller.cancelWorkflowRun(it) },
                    onShowWorkflowProposal = { controller.showWorkflowProposal(it) },
                    onApproveWorkflowProposal = { controller.approveWorkflowProposal(it) },
                    onRejectWorkflowProposal = { controller.rejectWorkflowProposal(it) },
                    onLoadCronRuns = { controller.loadCronRuns(it) },
                    onToggleCronJobExpanded = { controller.toggleCronJobExpanded(it) },
                    onContinueCronRunInChat = { job, run -> controller.continueInChatFromCronRun(job, run) },
                    onPauseCronJob = { controller.pauseCronJob(it) },
                    onResumeCronJob = { controller.resumeCronJob(it) },
                    onRunCronJobNow = { controller.runCronJobNow(it) },
                    onConfirmCronJob = { controller.confirmCronJob(it) },
                    onMemoryQueryChange = { controller.updateMemoryQuery(it) },
                    onSearchMemory = { controller.searchMemory() },
                    onForgetMemory = { controller.forgetMemory(it) },
                    onAcceptProfileFact = { controller.acceptProfileFact(it) },
                    onRejectProfileFact = { controller.rejectProfileFact(it) },
                    onForgetProfileFact = { controller.forgetProfileFact(it) },
                    onSelectMemorySubTab = { controller.selectMemorySovereignSubTab(it) },
                    onGraphQueryChange = { controller.updateMemoryGraphQuery(it) },
                    onSearchMemoryGraph = { controller.searchMemoryGraph() },
                    onToggleConsolidateIgnoreIdle = { controller.toggleConsolidateIgnoreIdle(it) },
                    onConsolidateMemoryNow = { controller.consolidateMemoryNow() },
                    onRebuildMemoryGraph = { controller.rebuildMemoryGraph() },
                    onSelectPlaybookFilter = { controller.selectPlaybookFilter(it) },
                    onInspectPlaybook = { controller.inspectPlaybook(it) },
                    onDismissPlaybook = { controller.dismissPlaybookSheet() },
                    onApprovePlaybook = { controller.approvePlaybook(it) },
                    onRetirePlaybook = { controller.retirePlaybook(it) },
                    onCryptographicForget = { kind, id -> controller.requestCryptographicForget(kind, id) },
                    onRebuildDerivedIndices = { controller.rebuildDerivedIndices() },
                    onPauseGoal = { controller.pauseGoal(it) },
                    onResumeGoal = { controller.resumeGoal(it) },
                    onCheckGoal = { controller.checkGoal(it) },
                    onContinueGoalInChat = { controller.continueGoalInChat(it) },
                    onOpenActiveNodes = { controller.openActiveNodes(returnTo = AppRoute.OPERATIONS) },
                    onOpenHealthEvolution = { controller.openHealthEvolution() },
                ),
            )
        }

        AppRoute.PLUGINS_HUB -> {
            PluginsHubScreen(
                state = state.pluginsHub,
                personas = state.personas,
                callbacks = PluginsHubCallbacks(
                    onBack = { controller.navigateBack() },
                    onRefresh = { controller.refreshPluginsHub() },
                    onSearchChange = { controller.setPluginsHubSearch(it) },
                    onFilterChange = { controller.setPluginsHubFilter(it) },
                    onInstallPluginRef = { controller.installPluginFromHub(it) },
                    onInstallSkillRef = { controller.installSkillFromHub(it) },
                    onApprovePlugin = { id, digest, enableAura ->
                        controller.approvePluginFromHub(id, digest, enableAura)
                    },
                    onDisablePlugin = { controller.disablePlugin(it) },
                    onRemovePlugin = { controller.removePlugin(it) },
                    onApproveMcpTrust = { controller.approveMcpTrust(it) },
                    onRevokeMcpTrust = { controller.revokeMcpTrust(it) },
                    onTogglePluginPersona = { pluginId, personaId, enable ->
                        controller.togglePluginPersonaFromHub(pluginId, personaId, enable)
                    },
                    onToggleMcpPersona = { entry, personaId, enable ->
                        controller.toggleMcpPersonaFromHub(entry, personaId, enable)
                    },
                    onSavePluginSecrets = { pluginId, isOAuth, secrets, onSuccess ->
                        controller.savePluginSecretsFromHub(pluginId, isOAuth, secrets, onSuccess)
                    },
                    onStartOAuth = { id, preferPaste -> controller.startPluginOAuthFromHub(id, preferPaste) },
                    onCompleteOAuthPaste = { pluginId, st, url, onSuccess ->
                        controller.completePluginOAuthPasteFromHub(pluginId, st, url, onSuccess)
                    },
                    onAddMcpServer = { name, transport, cmd, args, url, secEnvKey, secVault, secVal, compatAck, enableAura, onSuccess ->
                        controller.addMcpServerFromHub(
                            name, transport, cmd, args, url, secEnvKey, secVault, secVal, compatAck, enableAura, onSuccess,
                        )
                    },
                    onDismissNotice = { controller.dismissPluginsHubNotice() },
                ),
            )
        }

        AppRoute.INTEGRATIONS -> {
            IntegrationsScreen(
                state = state.integrationsHub,
                onBack = { controller.navigateBack() },
                onSelectTab = { controller.selectIntegrationsTab(it) },
                onRefresh = { controller.refreshIntegrationsHub() },
                onReviewPlugin = { controller.reviewPlugin(it) },
                onApprovePlugin = { id, digest -> controller.approvePlugin(id, digest) },
                onDisablePlugin = { controller.disablePlugin(it) },
                onRemovePlugin = { controller.removePlugin(it) },
                onApproveMcpTrust = { controller.approveMcpTrust(it) },
                onRevokeMcpTrust = { controller.revokeMcpTrust(it) },
                onAddFederationPeer = { name, url -> controller.addFederationPeer(name, url) },
                onApproveFederationPeer = { name, scopes -> controller.approveFederationPeer(name, scopes) },
                onRevokeFederationPeer = { controller.revokeFederationPeer(it) },
                onCancelFederationTask = { controller.cancelFederationTask(it) },
                onCopyText = { text ->
                    callbacks.onCopyText(text)
                    controller.showToast("Copied")
                },
            )
        }

        AppRoute.REVIEWER_SAFETY -> {
            ReviewerSafetyScreen(
                state = state.reviewerSafety,
                callbacks = ReviewerSafetyCallbacks(
                    onBack = { controller.navigateBack() },
                    onRefresh = { controller.refreshReviewerSafety() },
                    onSelectTab = { controller.selectReviewerSafetyTab(it) },
                    onPauseReviewer = { controller.pauseReviewer() },
                    onResumeReviewer = { controller.resumeReviewerWithBiometric() },
                    onFilterRuleEffect = { controller.filterReviewerRulesEffect(it) },
                    onToggleRuleEnabledOnly = { controller.toggleReviewerRulesEnabledOnly(it) },
                    onInspectRule = { controller.inspectReviewerRule(it) },
                    onDismissRuleDetail = { controller.dismissReviewerRuleDetail() },
                    onUndoRule = { controller.undoReviewerRule(it) },
                    onDeleteRule = { controller.deleteReviewerRule(it) },
                    onAcceptSuggestion = { controller.acceptReviewerSuggestion(it) },
                    onDismissSuggestion = { controller.dismissReviewerSuggestion(it) },
                    onSendDigestNow = { controller.sendReviewerDigestNow() },
                    onRequestApprovalMode = { controller.requestApprovalModeChange(it) },
                    onRequestSandboxMode = { controller.requestSandboxModeChange(it) },
                    onEnableAdminModeTtl = { controller.enableAdminModeWithTtl(it) },
                    onLockAdminMode = { controller.lockAdminMode() },
                    onConfirmSecurityDowngrade = { controller.confirmSecurityDowngrade() },
                    onDismissSecurityDowngrade = { controller.dismissSecurityDowngrade() },
                    onResetSecurityModes = { controller.resetSecurityModes() },
                    onToggleUsageEntries = { controller.toggleUsageEntries() },
                ),
            )
        }

        AppRoute.HEALTH_EVOLUTION -> {
            HealthEvolutionScreen(
                state = state.healthEvolution,
                callbacks = HealthEvolutionCallbacks(
                    onBack = { controller.navigateBack() },
                    onRefresh = { controller.refreshHealthEvolution() },
                    onSelectTab = { controller.selectHealthEvolutionTab(it) },
                    onFilterLimitations = { controller.filterLimitationsStatus(it) },
                    onInspectLimitation = { controller.inspectLimitation(it) },
                    onDismissLimitationDetail = { controller.dismissLimitationDetail() },
                    onAddLimitation = { s, cat, sev -> controller.addLimitation(s, cat, sev) },
                    onTriageLimitation = { id, st, note -> controller.triageLimitation(id, st, note) },
                    onPromoteLimitationToEval = { id, slug -> controller.promoteLimitationToEval(id, slug) },
                    onInspectProposal = { controller.inspectImproveProposal(it) },
                    onDismissProposalDetail = { controller.dismissProposalDetail() },
                    onDecideProposal = { id, dec -> controller.decideImproveProposal(id, dec) },
                    onUndoProposal = { id, reason -> controller.undoImproveProposal(id, reason) },
                    onChangeZoneLevel = { z, l -> controller.changeImproveZoneLevel(z, l) },
                    onControlImproveLoop = { controller.controlImproveLoop(it) },
                    onRunImproveNow = { controller.runImproveCycleNow() },
                    onFilterEvals = { controller.filterEvalsStatus(it) },
                    onRunEvals = { controller.runEvalsNow(it) },
                    onActivateEval = { controller.activateEvalCase(it) },
                    onRetireEval = { id, reason -> controller.retireEvalCase(id, reason) },
                    onCompareEvals = { b, c -> controller.compareEvalRuns(b, c) },
                    onFilterClientErrorsStatus = { controller.filterClientErrorsStatus(it) },
                    onFilterClientErrorsPlatform = { controller.filterClientErrorsPlatform(it) },
                    onInspectClientError = { controller.inspectClientError(it) },
                    onDismissClientErrorDetail = { controller.dismissClientErrorDetail() },
                    onUpdateClientErrorStatus = { id, st -> controller.updateClientErrorStatus(id, st) },
                    onPromoteClientErrorToLimitation = { id, note -> controller.promoteClientErrorToLimitation(id, note) },
                    onDeleteClientError = { controller.deleteClientError(it) },
                    onInstallBrowserRuntime = { controller.installBrowserRuntime() },
                    onInstallCodeRuntimes = { controller.installCodeRuntimes() },
                    onCreateStationBackup = { controller.createStationBackup() },
                ),
            )
        }

        AppRoute.SMART_HOME -> {
            SmartHomeScreen(
                state = state.smartHome,
                onBack = { controller.navigateBack() },
                onRefresh = { controller.refreshSmartHome() },
                onSelectTab = { controller.selectSmartHomeTab(it) },
                onActuateReversible = { ent, svc, data -> controller.actuateSmartHomeReversible(ent, svc, data) },
                onSecurityActuate = { ent, svc -> controller.securityActuateSmartHome(ent, svc) },
                onDismissOverriddenBanner = { controller.dismissSmartHomeOverriddenBanner() },
                onSyncDevices = { controller.syncSmartHomeDevices() },
                onAllowDevice = { id, mode, hz -> controller.allowSmartHomeDevice(id, mode, hz) },
                onRevokeDevice = { controller.revokeSmartHomeDevice(it) },
                onUpsertRule = { n, t, k, en -> controller.upsertSmartHomeRule(n, t, k, en) },
                onDeleteRule = { controller.deleteSmartHomeRule(it) },
            )
        }

        AppRoute.FIDUCIARY_CENTER -> {
            FiduciaryCenterScreen(
                state = state.fiduciaryCenter,
                callbacks = FiduciaryCenterCallbacks(
                    onBack = { controller.navigateBack() },
                    onRefresh = { controller.refreshFiduciaryCenter() },
                    onSelectTab = { controller.selectFiduciaryTab(it) },
                    onEmergencyHalt = { controller.triggerEmergencyHalt(it) },
                    onBiometricResume = { controller.requestBiometricResume() },
                    onSaveConstitution = { tx, daily, domains -> controller.requestSaveConstitution(tx, daily, domains) },
                    onPromoteTrustClass = { cls, lvl -> controller.requestPromoteTrustClass(cls, lvl) },
                    onConfirmEstateCheckin = { nonce -> controller.requestEstateCheckin(nonce) },
                    onDismissEstateCheckinSheet = { controller.dismissEstateCheckinSheet() },
                    onConfigureEstate = { k, n, days, p, s, pm -> controller.requestConfigureEstate(k, n, days, p, s, pm) },
                    onCascadeRevokeGrant = { controller.cascadeRevokeGrant(it) },
                    onIssueGrant = { actor, aud, scopes, maxUses -> controller.requestIssueGrant(actor, aud, scopes, maxUses) },
                    onInspectReceipt = { controller.inspectActionReceipt(it) },
                    onDismissReceiptSheet = { controller.dismissReceiptSheet() },
                    onShareReceiptJson = { receipt ->
                        val raw = dev.aura.mobile.protocol.AuraWireJson.encodeToString(
                            dev.aura.mobile.crypto.ActionReceiptPayload.serializer(),
                            receipt,
                        )
                        callbacks.onShareText(raw)
                    },
                    onOpenPolicySettings = {
                        controller.openConfigControl(
                            initialTab = ConfigSectionTab.FIDUCIARY_PRIVACY,
                            returnTo = AppRoute.FIDUCIARY_CENTER,
                        )
                    },
                ),
            )
        }

        else -> Unit
    }
}

@Composable
private fun AuraSettingsAndConfigRouteScreen(
    route: AppRoute,
    state: AuraUiState,
    controller: AuraAppController,
    callbacks: AuraAppRootCallbacks,
    appVersion: String,
    onRequestSignOut: () -> Unit,
) {
    when (route) {
        AppRoute.SETTINGS -> {
            SettingsScreen(
                state = state,
                appVersion = appVersion,
                callbacks = SettingsScreenCallbacks(
                    onBack = { controller.navigate(AppRoute.CHAT) },
                    onOpenIntegrations = { controller.openIntegrationsHub(returnTo = AppRoute.SETTINGS) },
                    onSelectPalette = { controller.updatePalette(it) },
                    onSelectThemeMode = { controller.updateThemeMode(it) },
                    onToggleAppLock = { controller.setAppLockEnabled(it) },
                    onSelectDefaultDeliveryMode = { controller.setDefaultDeliveryMode(it) },
                    onUpdateTalkPreferences = { transform -> controller.updateTalkPreferences(transform) },
                    onReconnect = { controller.reconnectNow() },
                    onRefreshNotifications = { controller.refreshPushNotificationState() },
                    onEnableNotifications = { callbacks.onRequestPushPermission() },
                    onTurnOffNotifications = { controller.turnOffNotifications() },
                    onSendPushTest = { controller.sendSelfPushTest() },
                    onToggleServerQuietHours = { controller.toggleServerQuietHours(it) },
                    onTogglePushLearnMore = { controller.togglePushLearnMore() },
                    onOpenAppSettings = callbacks.onOpenAppSettings,
                    onRotateCredential = { controller.rotateCredentialNow() },
                    onRequestSignOut = onRequestSignOut,
                    onOpenDevicesAndNodes = { controller.openDevicesAndNodes(returnTo = AppRoute.SETTINGS) },
                    onOpenLinkWebSession = { controller.openLinkWebSessionSheet() },
                    onOpenProjects = { controller.openProjectsSettings(returnTo = AppRoute.SETTINGS) },
                    onOpenReviewerSafety = { controller.openReviewerSafety(returnTo = AppRoute.SETTINGS) },
                    onOpenConfigControl = { tab -> controller.openConfigControl(tab, returnTo = AppRoute.SETTINGS) },
                    onOpenFiduciaryCenter = { controller.openFiduciaryCenter(returnTo = AppRoute.SETTINGS) },
                    onOpenPrivacyEdge = { controller.openPrivacyEdge(returnTo = AppRoute.SETTINGS) },
                    onOpenMeshSync = { controller.openMeshSync(returnTo = AppRoute.SETTINGS) },
                    onOpenServerUpdates = { controller.openServerUpdates(returnTo = AppRoute.SETTINGS) },
                    onCheckForAppUpdate = { controller.checkForAppUpdate() },
                    onDownloadAppUpdate = { controller.downloadAndVerifyAppUpdate() },
                    onInstallAppUpdate = { controller.installVerifiedAppUpdate() },
                ),
            )
        }

        AppRoute.SERVER_UPDATES -> {
            ServerUpdateScreen(
                updateState = state.serverUpdate,
                callbacks = ServerUpdateScreenCallbacks(
                    onBack = { controller.navigateBack() },
                    onSelectChannel = { ch -> controller.selectServerUpdateChannel(ch) },
                    onCheckNow = { controller.refreshServerUpdateState(refresh = true) },
                    onApplyUpdate = { controller.applyServerUpdate() },
                    onRollback = { ver, sha -> controller.rollbackServerUpdate(ver, sha) },
                    onCopyCommand = { cmd ->
                        callbacks.onCopyText(cmd)
                        controller.showToast("Command copied")
                    },
                ),
            )
        }

        AppRoute.PROJECTS -> {
            ProjectsSettingsScreen(
                projects = state.projects,
                managementState = state.projectsManagement,
                nodeTargets = state.nodeTargets,
                callbacks = ProjectsSettingsCallbacks(
                    onBack = { controller.navigateBack() },
                    onRefresh = {
                        controller.refreshProjects()
                        controller.refreshNodeTargets()
                    },
                    onToggleShowArchived = { controller.toggleShowArchivedProjects(it) },
                    onOpenNewProject = { controller.openAddProjectSheet() },
                    onEditProject = { controller.openAddProjectSheet(it) },
                    onTogglePin = { controller.togglePinProject(it) },
                    onSetArchived = { pid, archived -> controller.setProjectArchived(pid, archived) },
                    onDeleteProject = { pid -> controller.deleteProject(pid) },
                    onOpenAddFolder = { pid -> controller.openAddFolderForProject(pid) },
                    onUpdateManagement = { transform -> controller.updateProjectsManagement(transform) },
                    onValidateFolderPath = { pid -> controller.validateProjectFolderPath(pid) },
                    onAddStationFolder = { pid -> controller.addStationFolderToProject(pid) },
                    onAddNodeFolder = { pid, devId, alias, ro -> controller.addNodeFolderToProject(pid, devId, alias, ro) },
                    onSetFolderPrimary = { pid, fid -> controller.setProjectFolderPrimary(pid, fid) },
                    onToggleFolderReadOnly = { pid, folder -> controller.toggleProjectFolderReadOnly(pid, folder) },
                    onRenameFolder = { pid, fid, alias -> controller.renameProjectFolder(pid, fid, alias) },
                    onRemoveFolder = { pid, fid -> controller.removeProjectFolder(pid, fid) },
                    onApproveNodeFolder = { devId, alias -> controller.approveNodeWorkspace(devId, alias) },
                    onOpenPairNode = { controller.openAddNodeWizard(AddNodeRoleOption.EXECUTOR) },
                ),
            )
        }

        AppRoute.SETUP_WIZARD -> {
            var showSetupQr by remember { mutableStateOf(false) }
            if (showSetupQr) {
                callbacks.qrScannerSlot(
                    { scanned ->
                        showSetupQr = false
                        controller.updateSetupWizardUri(scanned)
                    },
                    { showSetupQr = false },
                )
            } else {
                SetupWizardScreen(
                    state = state.setupWizard,
                    callbacks = SetupWizardCallbacks(
                        onBack = { controller.navigateSetupStepBack() },
                        onSignIn = { controller.navigate(AppRoute.ONBOARDING) },
                        onOpenQrScanner = { showSetupQr = true },
                        onUpdateSetupUri = { controller.updateSetupWizardUri(it) },
                        onTogglePasteLinkField = { controller.toggleSetupPasteLinkField(it) },
                        onToggleTechnicalDetails = { controller.toggleSetupTechnicalDetails(it) },
                        onCopyCommand = { cmd ->
                            callbacks.onCopyText(cmd)
                            controller.showToast("Copied")
                        },
                        onClaimDevice = { controller.claimSetupOwnerDevice() },
                        onSelectProvider = { controller.selectSetupProvider(it) },
                        onUseAnotherAi = { controller.clearSetupProvider() },
                        onToggleAnotherProvider = { controller.toggleSetupAnotherProvider(it) },
                        onUpdateApiKey = { controller.updateSetupApiKey(it) },
                        onSelectCustomProtocol = { controller.selectSetupCustomProtocol(it) },
                        onUpdateCustomBaseUrl = { controller.updateSetupCustomBaseUrl(it) },
                        onUpdateModelId = { controller.updateSetupModelId(it) },
                        onRunCheck = { controller.runSetupAiCheck() },
                        onCancelCheck = { controller.cancelSetupAiCheck() },
                        onConfirmPrivateEndpoint = { controller.runSetupAiCheck(confirmPrivateEndpoint = true) },
                        onGiveMoreRoom = { controller.runSetupAiCheck(giveMoreRoom = true) },
                        onToggleModelPicker = { controller.toggleSetupModelPicker(it) },
                        onSelectModelAndRecheck = { controller.selectSetupModelAndRecheck(it) },
                        onToggleLimitEditor = { controller.toggleSetupLimitEditor(it) },
                        onUpdateDailyLimitDraft = { controller.updateSetupDailyLimitDraft(it) },
                        onContinueToBasics = { controller.continueSetupToBasics() },
                        onUpdateOwnerName = { controller.updateSetupOwnerName(it) },
                        onSelectApprovalMode = { controller.selectSetupApprovalMode(it) },
                        onToggleTimeZonePicker = { controller.toggleSetupTimeZonePicker(it) },
                        onSelectTimeZone = { controller.selectSetupTimeZone(it) },
                        onFinishSetup = { controller.finishSetupWizard() },
                        onRetryRestartWait = { controller.retrySetupRestartWait() },
                        onTurnOnNotifications = { callbacks.onRequestPushPermission() },
                        onOpenPlugins = { controller.openPluginsFromSetupReady() },
                        onOpenFolders = { controller.openFoldersFromSetupReady() },
                        onOpenExternalUrl = { url -> callbacks.onOpenExternalUrl(url) },
                        onEnterApp = { controller.completeOnboarding() },
                    ),
                )
            }
        }

        AppRoute.CONFIG_CONTROL -> {
            ConfigControlScreen(
                state = state.configControl.copy(runtimePersonas = state.personas),
                callbacks = ConfigControlCallbacks(
                    onBack = { controller.navigateBack() },
                    onSelectTab = { controller.selectConfigTab(it) },
                    onRefresh = { controller.refreshConfigControl() },
                    onValidateAndPreview = { patch, reason -> controller.validateConfigPatch(patch, reason) },
                    onConfirmPendingPatch = { controller.confirmPendingConfigPatch(restartAfterApply = false) },
                    onConfirmPendingPatchWithRestart = { controller.confirmPendingConfigPatch(restartAfterApply = true) },
                    onDismissPendingPlan = { controller.dismissPendingConfigPlan() },
                    onPutSecret = { name, value, scope -> controller.putVaultSecret(name, value, scope) },
                    onDeleteSecret = { name, force -> controller.deleteVaultSecret(name, force) },
                    onTestConnection = { req -> controller.testConfigConnection(req) },
                    onTestAndDiscoverProvider = { pid, req -> controller.testAndDiscoverProvider(pid, req) },
                    onDiscoverModels = { req -> controller.discoverConfigModels(req) },
                    onClearDiscoveredModels = { controller.clearDiscoveredConfigModels() },
                    onMigrateLegacySecrets = { items, verify -> controller.migrateLegacySecrets(items, verify) },
                    onClearMigrationResult = { controller.clearLegacyMigrationResult() },
                    onRollbackToRevision = { rev, reason -> controller.rollbackConfigToRevision(rev, reason) },
                    onExportYaml = { controller.exportConfigYaml() },
                    onImportYaml = { yaml, reason -> controller.importConfigYaml(yaml, reason) },
                    onRequestRestart = { controller.requestServerRestart() },
                    onRetryRestartWait = { controller.retryConfigRestartWait() },
                    onUpdateInspectorQuery = { controller.updateInspectorQuery(it) },
                    onOpenPairedDevices = {
                        controller.openDevicesAndNodes(returnTo = AppRoute.CONFIG_CONTROL)
                    },
                ),
            )
        }

        else -> Unit
    }
}

@Composable
private fun AuraNodesAndEdgeRouteScreen(
    route: AppRoute,
    state: AuraUiState,
    controller: AuraAppController,
    callbacks: AuraAppRootCallbacks,
) {
    when (route) {
        AppRoute.DEVICES_AND_NODES -> {
            DevicesAndNodesScreen(
                activeTab = state.devicesAndNodesTab,
                nodeTargets = state.nodeTargets,
                nodeTargetsLoading = state.nodeTargetsLoading,
                nodeTargetsError = state.nodeTargetsError,
                busyNodeId = state.busyNodeTargetId,
                pairedDevicesState = state.pairedDevices,
                currentDeviceId = state.paired?.deviceId,
                deviceCapabilitiesState = state.nodeUiState,
                webSessionsState = state.webSessions,
                callbacks = DevicesAndNodesCallbacks(
                    onBack = { controller.navigateBack() },
                    onRefresh = {
                        controller.refreshNodeTargets()
                        controller.refreshPairedDevices()
                        controller.refreshWebSessions()
                        controller.refreshNodeCapabilities()
                        controller.refreshNodeAudit()
                    },
                    onSelectTab = { controller.selectDevicesAndNodesTab(it) },
                    onOpenLinkWebSession = { controller.openLinkWebSessionSheet() },
                    onOpenPairCompanion = { controller.openAddNodeWizard(AddNodeRoleOption.COMPANION) },
                    onOpenAddNode = { controller.openAddNodeWizard(AddNodeRoleOption.EXECUTOR) },
                    onRevokeWebSession = { sid -> controller.revokeWebSession(sid) },
                    onRevokeAllWebSessions = { controller.revokeAllWebSessions() },
                    onApproveWorkspace = { id, alias -> controller.approveNodeWorkspace(id, alias) },
                    onDisableWorkspace = { id, alias -> controller.disableNodeWorkspace(id, alias) },
                    onPanicHalt = { id -> controller.panicHaltNode(id) },
                    onResumeNode = { id -> controller.resumeNodeTarget(id) },
                    onRenameDevice = { id, name -> controller.renamePairedDevice(id, name) },
                    onRevokeDevice = { id -> controller.revokePairedDevice(id) },
                    onGrantCapabilities = { id, csv -> controller.grantPairedDeviceCapabilities(id, csv) },
                    onToggleCapability = { cap, enabled ->
                        if (enabled) {
                            controller.requestEnableNodeCapability(cap.capabilityId, cap.policy)
                        } else {
                            controller.disableNodeCapability(cap.capabilityId)
                        }
                    },
                    onSelectPolicy = { cap, policy ->
                        controller.requestEnableNodeCapability(cap.capabilityId, policy)
                    },
                    onGrantPermission = { cap -> callbacks.onRequestNodePermission(cap.capabilityId) },
                ),
            )
        }

        AppRoute.DEVICE_CAPABILITIES -> {
            DeviceCapabilitiesScreen(
                state = state.nodeUiState,
                onToggleCapability = { cap, enabled ->
                    if (enabled) {
                        controller.requestEnableNodeCapability(cap.capabilityId, cap.policy)
                    } else {
                        controller.disableNodeCapability(cap.capabilityId)
                    }
                },
                onSelectPolicy = { cap, policy ->
                    controller.requestEnableNodeCapability(cap.capabilityId, policy)
                },
                onOpenActivityLog = {
                    controller.refreshNodeAudit()
                    controller.navigate(AppRoute.DEVICE_ACTIVITY_LOG)
                },
                onBack = { controller.navigateBack() },
                onGrantPermission = { cap -> callbacks.onRequestNodePermission(cap.capabilityId) },
            )
        }

        AppRoute.DEVICE_ACTIVITY_LOG -> {
            DeviceActivityLogScreen(
                entries = state.nodeUiState.auditEntries,
                onBack = { controller.navigateBack() },
            )
        }

        AppRoute.ACTIVE_NODES -> {
            ActiveNodesScreen(
                activeTab = state.activeNodesTab,
                nodeTargets = state.nodeTargets,
                loading = state.nodeTargetsLoading,
                error = state.nodeTargetsError,
                busyNodeId = state.busyNodeTargetId,
                activeTasksCount = state.activity.activeRunCount,
                ambientFleetAvailable = state.ambientFleetAvailable,
                ambientFleetState = state.ambientFleet,
                deviceState = state.nodeUiState,
                callbacks = ActiveNodesCallbacks(
                    onBack = { controller.navigateBack() },
                    onRefresh = {
                        controller.refreshNodeTargets()
                        if (state.ambientFleetAvailable) controller.refreshAmbientFleet()
                    },
                    onSelectTab = { controller.selectActiveNodesTab(it) },
                    onOpenAddNode = { controller.openAddNodeWizard(AddNodeRoleOption.EXECUTOR) },
                    onChatOnNode = { id, alias -> controller.chatOnNode(id, alias) },
                    onPanicHalt = { id -> controller.panicHaltNode(id) },
                    onResumeNode = { id -> controller.resumeNodeTarget(id) },
                    onSelectAmbientTab = { controller.selectAmbientFleetTab(it) },
                    onToggleCapability = { cap, enabled ->
                        if (enabled) {
                            controller.requestEnableNodeCapability(cap.capabilityId, cap.policy)
                        } else {
                            controller.disableNodeCapability(cap.capabilityId)
                        }
                    },
                    onSelectPolicy = { cap, policy ->
                        controller.requestEnableNodeCapability(cap.capabilityId, policy)
                    },
                    onOpenActivityLog = {
                        controller.openDevicesAndNodes(
                            tab = DevicesAndNodesTab.ACTIVITY_LOG,
                            returnTo = AppRoute.ACTIVE_NODES,
                        )
                    },
                    onGrantPermission = { cap -> callbacks.onRequestNodePermission(cap.capabilityId) },
                    onApproveAmbientNode = { id, sha -> controller.approveAmbientNode(id, sha) },
                    onRevokeAmbientNode = { controller.revokeAmbientNode(it) },
                    onActuateAmbientNode = { id, hz, act -> controller.actuateAmbientNode(id, hz, act) },
                    onUpsertAmbientRule = { name, ev, act, node, hz ->
                        controller.upsertAmbientRule(name, ev, act, node, hz)
                    },
                ),
            )
        }

        AppRoute.ASTRAL_REMOTE -> {
            AstralRemoteScreen(
                state = state.astralRemote.copy(
                    busy = state.astralRemote.busy || state.approvalBusy,
                    pendingDesktopApprovals = filterPendingDesktopApprovals(state.approvals),
                ),
                callbacks = AstralRemoteCallbacks(
                    onBack = { controller.navigateBack() },
                    onRefresh = { controller.refreshAstralRemote() },
                    onRetry = { controller.refreshAstralRemote() },
                    onAddComputer = { controller.openAddNodeWizard(AddNodeRoleOption.EXECUTOR) },
                    onSelectNode = { controller.selectAstralNode(it) },
                    onSwitchMode = { id, mode -> controller.switchAstralSessionMode(id, mode) },
                    onTogglePause = { id, pause -> controller.toggleAstralSessionPause(id, pause) },
                    onAbortSession = { controller.abortAstralSession(it) },
                    onPanicAll = { controller.panicAllAstralSessions() },
                    onApproveCommit = { controller.approveInlineApproval(it) },
                    onDenyCommit = { controller.rejectInlineApproval(it) },
                    onOpenCompileSkill = { controller.openAstralCompileSkill(it) },
                    onDismissCompileSkill = { controller.dismissAstralCompileSkill() },
                    onUpdateCompileName = { controller.updateAstralCompileName(it) },
                    onUpdateCompileDescription = { controller.updateAstralCompileDescription(it) },
                    onSubmitCompileSkill = { controller.submitAstralCompileSkill() },
                    onReviewCompiledSkill = { controller.reviewCompiledAstralSkill(it) },
                    onActivateReviewedSkill = { controller.activateReviewedAstralSkill() },
                    onDismissSkillReview = { controller.dismissAstralSkillReview() },
                    onDismissModeNotice = { controller.dismissAstralModeNotice() },
                ),
            )
        }

        AppRoute.AMBIENT_FLEET -> {
            AmbientFleetScreen(
                fleetState = state.ambientFleet,
                deviceState = state.nodeUiState,
                onBack = { controller.navigateBack() },
                onRefresh = { controller.refreshAmbientFleet() },
                onSelectTab = { controller.selectAmbientFleetTab(it) },
                onToggleCapability = { cap, enabled ->
                    if (enabled) {
                        controller.requestEnableNodeCapability(cap.capabilityId, cap.policy)
                    } else {
                        controller.disableNodeCapability(cap.capabilityId)
                    }
                },
                onSelectPolicy = { cap, policy ->
                    controller.requestEnableNodeCapability(cap.capabilityId, policy)
                },
                onOpenActivityLog = {
                    controller.refreshNodeAudit()
                    controller.navigate(AppRoute.DEVICE_ACTIVITY_LOG)
                },
                onGrantPermission = { cap -> callbacks.onRequestNodePermission(cap.capabilityId) },
                onApproveNode = { id, sha -> controller.approveAmbientNode(id, sha) },
                onRevokeNode = { controller.revokeAmbientNode(it) },
                onActuateNode = { id, hz, act -> controller.actuateAmbientNode(id, hz, act) },
                onUpsertRule = { name, ev, act, node, hz -> controller.upsertAmbientRule(name, ev, act, node, hz) },
            )
        }

        AppRoute.PRIVACY_EDGE -> {
            PrivacyEdgeScreen(
                state = state.privacyEdge,
                onBack = { controller.navigateBack() },
                onRefresh = { controller.refreshPrivacyEdge() },
                onRunScrubTest = { controller.runPrivacyScrubTest(it) },
                onClearScrubTest = { controller.clearPrivacyScrubTest() },
                onActivateSlmModel = { controller.activateLocalSlmModel(it) },
                onDeactivateSlm = { controller.deactivateLocalSlm() },
                onDeleteSlmModel = { controller.deleteLocalSlmModel(it) },
                onRunOfflineAdvisoryTest = { controller.runOfflineAdvisoryTriage(it) },
            )
        }

        AppRoute.MESH_SYNC -> {
            MeshSyncScreen(
                state = state.meshSync,
                onBack = { controller.navigateBack() },
                onRefresh = { controller.refreshMeshSync() },
                onSyncNow = { controller.triggerMeshSyncNow() },
                onApprovePeer = { controller.approveMeshPeer(it) },
                onRevokePeer = { controller.revokeMeshPeer(it) },
                onFailoverLeader = { controller.failoverMeshLeader(it) },
                onPairMeshNode = { controller.openAddNodeWizard(AddNodeRoleOption.STANDALONE_MESH) },
                onOpenPolicySettings = {
                    controller.openConfigControl(
                        initialTab = ConfigSectionTab.MESH_SYNC,
                        returnTo = AppRoute.MESH_SYNC,
                    )
                },
            )
        }

        else -> Unit
    }
}

@Composable
private fun AuraChatRouteScreen(
    state: AuraUiState,
    controller: AuraAppController,
    callbacks: AuraAppRootCallbacks,
    drawerState: androidx.compose.material3.DrawerState,
    onOpenPersonaSheet: () -> Unit,
    onOpenAttachSheet: () -> Unit,
    onOpenSkillSheet: () -> Unit,
    onSelectSessionActions: (SessionSummary) -> Unit,
    onOpenImageLightbox: (String) -> Unit,
) {
    val scope = rememberCoroutineScope()
    ModalNavigationDrawer(
        drawerState = drawerState,
        drawerContent = {
            DrawerContent(
                state = state,
                onNewSession = {
                    scope.launch { drawerState.close() }
                    controller.newSession()
                },
                onNewSessionInProject = { pid ->
                    scope.launch { drawerState.close() }
                    controller.createSessionInProject(pid)
                },
                onOpenAddProject = {
                    scope.launch { drawerState.close() }
                    controller.openAddProjectSheet()
                },
                onSelectGroupingMode = { controller.setDrawerGroupingMode(it) },
                onOpenInbox = {
                    scope.launch { drawerState.close() }
                    controller.navigate(AppRoute.INBOX)
                },
                onOpenTeam = {
                    scope.launch { drawerState.close() }
                    controller.openTeam(returnTo = AppRoute.CHAT)
                },
                onOpenWorkspaceHub = {
                    scope.launch { drawerState.close() }
                    controller.navigate(AppRoute.WORKSPACE_HUB)
                },
                onSelectSession = { s ->
                    scope.launch { drawerState.close() }
                    controller.openSession(s)
                },
                onOpenSessionActions = { s ->
                    scope.launch { drawerState.close() }
                    onSelectSessionActions(s)
                },
                onOpenSettings = {
                    scope.launch { drawerState.close() }
                    controller.navigate(AppRoute.SETTINGS)
                },
                onLoadMoreSessions = { controller.loadMoreSessions() },
            )
        },
    ) {
        ChatScreen(
            state = state,
            callbacks = ChatScreenCallbacks(
                onOpenDrawer = { scope.launch { drawerState.open() } },
                onOpenPersonaSheet = onOpenPersonaSheet,
                onNewSession = { controller.newSession() },
                onOpenInbox = { controller.navigate(AppRoute.INBOX) },
                onOpenCanvas = { panelId ->
                    if (panelId == "pnl_smarthome_status" && state.smartHomeAvailable) {
                        controller.openSmartHome()
                    } else {
                        controller.openCanvasPanel(panelId)
                    }
                },
                onOpenAttachSheet = onOpenAttachSheet,
                onOpenVoice = { controller.enterTalkMode() },
                onSendMessage = { controller.sendMessage(it) },
                onDraftChange = { controller.updateSessionDraft(it) },
                onRetryRefreshSession = { controller.retryRefreshActiveSession() },
                onRetryOutbox = { controller.retryOutboxItem(it) },
                onDiscardOutbox = { controller.discardOutboxItem(it) },
                onCancelTurn = { controller.cancelActiveTurn() },
                onContinueCrossChannel = { controller.continueCrossChannelInApp() },
                onInspectApproval = { controller.inspectApproval(it) },
                onApproveInline = { controller.approveInlineApproval(it) },
                onRejectInline = { controller.rejectInlineApproval(it) },
                onAnswerClarificationSelected = { card, qid, prompt, labels ->
                    controller.answerClarificationSelected(card, qid, prompt, labels)
                },
                onAnswerClarificationFreeText = { card, text ->
                    controller.answerClarificationFreeText(card, text)
                },
                onRemoveAttachment = { controller.removePendingAttachment(it) },
                onLoadAttachmentPreview = { controller.loadAttachmentPreview(it) },
                onOpenImageLightbox = onOpenImageLightbox,
                onSaveAttachment = callbacks.onSaveAttachment,
                onOpenAttachment = callbacks.onOpenAttachment,
                onShareAttachment = callbacks.onShareAttachment,
                onCopyText = { text ->
                    callbacks.onCopyText(text)
                    controller.showToast("Copied")
                },
                onShareText = callbacks.onShareText,
                onSelectTierHint = { controller.setTierHint(it) },
                onSelectEffortHint = { controller.selectEffortHint(it) },
                onSelectDeliveryMode = { controller.setDeliveryMode(it) },
                onSelectSessionApprovalMode = { mode ->
                    controller.updateActiveSessionSecurity(
                        approvalModePresent = true,
                        approvalMode = mode,
                    )
                },
                onSelectSessionSandboxMode = { mode, ttl ->
                    controller.updateActiveSessionSecurity(
                        sandboxModePresent = true,
                        sandboxMode = mode,
                        sandboxTtl = ttl,
                    )
                },
                onLockGlobalAdminMode = { controller.lockAdminMode() },
                onRefreshSecurityExpiry = { controller.refreshSecurityAndSessionsOnExpiry() },
                onSelectProject = { controller.selectActiveProject(it) },
                onOpenAddProject = { controller.openAddProjectSheet() },
                onCheckProjectStatus = {
                    controller.refreshProjects()
                    controller.refreshNodeTargets()
                },
                onOpenRewind = { controller.openRewindSheet() },
                onOpenLiveAgents = { controller.openTeam(returnTo = AppRoute.CHAT) },
                onOpenRunDetail = { run, tab -> controller.openRunDetail(run, tab) },
                onRetryFailedRun = { run, higherBudget -> controller.retryFailedRun(run, higherBudget) },
                onOpenSkillPicker = onOpenSkillSheet,
                onClearSkill = { controller.selectSkill(null) },
                onLoadOlderEvents = { controller.loadOlderEvents() },
                onReviewAndConfirmCommand = { entry ->
                    controller.openOperationConfirmFromCommand(entry)
                },
                onRaiseBudgetLimit = { key, failure, keptMessage ->
                    controller.raiseBudgetLimitAndResend(key, failure, keptMessage)
                },
                onDismissBudgetLimitCard = { key ->
                    controller.dismissBudgetLimitCard(key)
                },
                onOpenBudgetSettings = {
                    controller.openConfigControl(ConfigSectionTab.MODELS_BUDGET, returnTo = AppRoute.CHAT)
                },
                onDismissAskAbout = { controller.clearActiveAskAboutDraft() },
                onJumpToTeamChatGroup = { sessionId, groupId ->
                    controller.jumpToTeamChatGroup(sessionId, groupId)
                },
                teamCardCallbacks = buildTeamWorkCardCallbacks(controller),
                inboxCardCallbacks = buildInboxItemCardCallbacks(controller, callbacks),
            ),
        )
    }
}

@Composable
private fun GlobalSovereignSafetyBanners(
    halted: Boolean,
    haltEventId: String,
    estateChallengePending: Boolean,
    blindRelayActive: Boolean,
    onBiometricResume: () -> Unit,
    onEstateCheckin: () -> Unit,
    onOpenMesh: () -> Unit,
) {
    val c = LocalAuraColors.current
    if (!halted && !estateChallengePending && !blindRelayActive) return
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .statusBarsPadding()
            .padding(horizontal = 12.dp, vertical = 6.dp),
        verticalArrangement = Arrangement.spacedBy(6.dp),
    ) {
        if (halted) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.dangerBg)
                    .border(1.dp, c.danger, RoundedCornerShape(AuraRadius.Md))
                    .padding(horizontal = 12.dp, vertical = 8.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Icon(AuraIcons.AlertTriangle, contentDescription = null, tint = c.danger, modifier = Modifier.size(18.dp))
                Column(modifier = Modifier.weight(1f)) {
                    Text("SYSTEM HALTED", style = MaterialTheme.typography.labelLarge, color = c.danger)
                    if (haltEventId.isNotBlank()) {
                        Text(haltEventId, style = MaterialTheme.typography.labelSmall, color = c.danger, maxLines = 1, overflow = TextOverflow.Ellipsis)
                    }
                }
                AuraActionButton(
                    label = "Biometric Resume",
                    onClick = onBiometricResume,
                    variant = AuraButtonVariant.Primary,
                    dense = true,
                )
            }
        }
        if (estateChallengePending) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.warnBg)
                    .border(1.dp, c.warn, RoundedCornerShape(AuraRadius.Md))
                    .padding(horizontal = 12.dp, vertical = 8.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Icon(AuraIcons.Clock, contentDescription = null, tint = c.warn, modifier = Modifier.size(18.dp))
                Text(
                    text = "Estate Check-In Required",
                    style = MaterialTheme.typography.labelMedium,
                    color = c.warn,
                    modifier = Modifier.weight(1f),
                )
                AuraActionButton(
                    label = "Confirm I'm Safe",
                    onClick = onEstateCheckin,
                    variant = AuraButtonVariant.Secondary,
                    dense = true,
                )
            }
        }
        if (blindRelayActive) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.surface2)
                    .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
                    .clickable(role = Role.Button, onClick = onOpenMesh)
                    .padding(horizontal = 12.dp, vertical = 6.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                Text("Synced via Blind Relay · Standby", style = MaterialTheme.typography.labelSmall, color = c.ink2)
                Icon(AuraIcons.ChevronRight, contentDescription = null, tint = c.ink3, modifier = Modifier.size(14.dp))
            }
        }
    }
}

@Composable
private fun AppLockOverlay(onUnlock: () -> Unit) {
    val c = LocalAuraColors.current
    val autoPromptGate = remember { dev.aura.mobile.security.AppLockAutoPromptGate() }
    LaunchedEffect(Unit) {
        if (autoPromptGate.onLockStateChanged(appLocked = true)) {
            onUnlock()
        }
    }
    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(c.bg)
            .statusBarsPadding()
            .navigationBarsPadding()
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
        AuraActionButton(
            label = "Unlock",
            variant = AuraButtonVariant.Primary,
            fullWidth = true,
            onClick = onUnlock,
            modifier = Modifier
                .padding(top = 20.dp)
                .widthIn(max = 320.dp),
        )
    }
}

@Composable
private fun SignedOutRevokedScreen(
    serverName: String,
    onPairAgain: () -> Unit,
) {
    val c = LocalAuraColors.current
    val copy = dev.aura.mobile.ui.state.resolvePairingProblemCopy(
        dev.aura.mobile.ui.state.PairingProblem.DisconnectedLater(serverName),
    )
    Column(
        modifier = Modifier
            .fillMaxSize()
            .background(c.bg)
            .statusBarsPadding()
            .navigationBarsPadding()
            .padding(28.dp),
        verticalArrangement = Arrangement.Center,
        horizontalAlignment = Alignment.CenterHorizontally,
    ) {
        Text(
            text = copy.title,
            style = MaterialTheme.typography.headlineSmall,
            color = c.ink,
            textAlign = TextAlign.Center,
        )
        Text(
            text = copy.body,
            style = MaterialTheme.typography.bodyMedium,
            color = c.ink2,
            textAlign = TextAlign.Center,
            modifier = Modifier.padding(top = 10.dp, bottom = 24.dp),
        )
        dev.aura.mobile.ui.components.AuraButton(
            label = copy.primaryLabel,
            style = dev.aura.mobile.ui.components.AuraButtonStyle.Solid,
            size = dev.aura.mobile.ui.components.AuraButtonSize.Card,
            fullWidth = true,
            onClick = onPairAgain,
            modifier = Modifier.widthIn(max = 320.dp),
        )
    }
}

@Composable
private fun PersonaPickerSheetContent(
    visible: Boolean,
    personas: List<PersonaSummary>,
    activePersona: String,
    recentPersonaIds: List<String>,
    onPick: (String) -> Unit,
) {
    val c = LocalAuraColors.current
    var searchQuery by remember { mutableStateOf("") }

    LaunchedEffect(visible) {
        if (!visible) searchQuery = ""
    }

    val ordered = remember(personas, recentPersonaIds) {
        orderPersonas(personas, recentPersonaIds)
    }
    val filtered = remember(ordered, searchQuery) {
        filterPersonas(ordered, searchQuery)
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .padding(start = 20.dp, end = 20.dp, top = 4.dp, bottom = 20.dp),
        verticalArrangement = Arrangement.spacedBy(10.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text(
                text = "Switch Persona",
                style = MaterialTheme.typography.titleMedium,
                color = c.ink,
            )
            Box(
                modifier = Modifier
                    .clip(RoundedCornerShape(99.dp))
                    .background(c.surface)
                    .border(1.dp, c.hairline, RoundedCornerShape(99.dp))
                    .padding(horizontal = 9.dp, vertical = 3.dp),
            ) {
                Text(
                    text = "${ordered.size} available",
                    style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.Medium),
                    color = c.ink3,
                )
            }
        }

        if (ordered.size > 4) {
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .clip(RoundedCornerShape(10.dp))
                    .background(c.surface)
                    .border(1.dp, c.hairline, RoundedCornerShape(10.dp))
                    .padding(horizontal = 12.dp, vertical = 9.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(8.dp),
            ) {
                Icon(
                    imageVector = AuraIcons.Search,
                    contentDescription = null,
                    tint = c.ink3,
                    modifier = Modifier.size(15.dp),
                )
                Box(modifier = Modifier.weight(1f)) {
                    if (searchQuery.isEmpty()) {
                        Text(
                            text = "Filter personas",
                            style = MaterialTheme.typography.bodyMedium,
                            color = c.ink3,
                        )
                    }
                    BasicTextField(
                        value = searchQuery,
                        onValueChange = { searchQuery = it },
                        textStyle = MaterialTheme.typography.bodyMedium.copy(color = c.ink),
                        cursorBrush = SolidColor(c.ink),
                        singleLine = true,
                        modifier = Modifier.fillMaxWidth(),
                    )
                }
                if (searchQuery.isNotEmpty()) {
                    IconButton(
                        onClick = { searchQuery = "" },
                        modifier = Modifier.size(48.dp),
                    ) {
                        Box(
                            modifier = Modifier
                                .size(22.dp)
                                .clip(CircleShape)
                                .background(c.surface2),
                            contentAlignment = Alignment.Center,
                        ) {
                            Icon(
                                imageVector = AuraIcons.Close,
                                contentDescription = "Clear search",
                                tint = c.ink2,
                                modifier = Modifier.size(12.dp),
                            )
                        }
                    }
                }
            }
        }

        LazyColumn(
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(max = 420.dp),
            verticalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            if (filtered.isEmpty()) {
                item(key = "no-personas") {
                    Text(
                        text = "No matching personas.",
                        style = MaterialTheme.typography.bodyMedium,
                        color = c.ink3,
                        modifier = Modifier.padding(vertical = 14.dp, horizontal = 4.dp),
                    )
                }
            } else {
                items(items = filtered, key = { it.id.lowercase() }) { persona ->
                    val selected = activePersona.equals(persona.id, ignoreCase = true)
                    Row(
                        modifier = Modifier
                            .fillMaxWidth()
                            .heightIn(min = 52.dp)
                            .clip(RoundedCornerShape(AuraRadius.Md))
                            .background(if (selected) c.surface2 else c.surface)
                            .border(
                                width = 1.dp,
                                color = if (selected) c.hairlineStrong else c.hairline,
                                shape = RoundedCornerShape(AuraRadius.Md),
                            )
                            .clickable(role = Role.Button) { onPick(persona.id) }
                            .padding(horizontal = 12.dp, vertical = 11.dp),
                        horizontalArrangement = Arrangement.spacedBy(12.dp),
                        verticalAlignment = Alignment.CenterVertically,
                    ) {
                        Box(
                            modifier = Modifier
                                .size(34.dp)
                                .clip(CircleShape)
                                .background(if (selected) c.primaryBg else c.surface2),
                            contentAlignment = Alignment.Center,
                        ) {
                            Text(
                                text = persona.monogramLetter(),
                                style = MaterialTheme.typography.labelMedium.copy(fontWeight = FontWeight.SemiBold),
                                color = if (selected) c.primaryFg else c.ink,
                            )
                        }
                        Column(
                            modifier = Modifier.weight(1f),
                            verticalArrangement = Arrangement.spacedBy(2.dp),
                        ) {
                            Row(
                                verticalAlignment = Alignment.CenterVertically,
                                horizontalArrangement = Arrangement.spacedBy(6.dp),
                            ) {
                                Text(
                                    text = persona.displayName(),
                                    style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.SemiBold),
                                    color = c.ink,
                                    maxLines = 1,
                                    overflow = TextOverflow.Ellipsis,
                                )
                                if (persona.isDefault) {
                                    Text(
                                        text = "Default",
                                        style = MaterialTheme.typography.labelSmall.copy(fontWeight = FontWeight.Normal),
                                        color = c.ink3,
                                    )
                                }
                            }
                            if (persona.description.isNotBlank()) {
                                Text(
                                    text = persona.description,
                                    style = MaterialTheme.typography.labelMedium,
                                    color = c.ink3,
                                    maxLines = 2,
                                    overflow = TextOverflow.Ellipsis,
                                )
                            }
                        }
                        if (selected) {
                            Icon(
                                imageVector = AuraIcons.Check,
                                contentDescription = "Selected",
                                tint = c.ink,
                                modifier = Modifier.size(17.dp),
                            )
                        }
                    }
                }
            }
        }
    }
}

private data class AttachOption(
    val key: String,
    val title: String,
    val subtitle: String,
    val icon: ImageVector,
)

@Composable
private fun AttachSheetContent(
    onPick: (String) -> Unit,
) {
    val c = LocalAuraColors.current
    val options = listOf(
        AttachOption("camera", "Take photo", "Capture with device camera", AuraIcons.Camera),
        AttachOption("photo", "Photo library", "Images & screenshots (vision)", AuraIcons.Image),
        AttachOption("file", "Files & documents", "PDFs and documents up to 25 MiB", AuraIcons.File),
        AttachOption("voice", "Talk mode", "Live conversation over audio", AuraIcons.Waveform),
    )

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .padding(start = 20.dp, end = 20.dp, top = 4.dp, bottom = 20.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Text(
            text = "Attach",
            style = MaterialTheme.typography.titleMedium,
            color = c.ink,
            modifier = Modifier.padding(bottom = 4.dp),
        )
        options.forEach { opt ->
            Row(
                modifier = Modifier
                    .fillMaxWidth()
                    .heightIn(min = 56.dp)
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.surface)
                    .clickable(role = Role.Button) { onPick(opt.key) }
                    .padding(horizontal = 14.dp, vertical = 12.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(12.dp),
            ) {
                Box(
                    modifier = Modifier
                        .size(36.dp)
                        .clip(RoundedCornerShape(10.dp))
                        .background(c.surface2),
                    contentAlignment = Alignment.Center,
                ) {
                    Icon(
                        imageVector = opt.icon,
                        contentDescription = null,
                        tint = c.ink,
                        modifier = Modifier.size(18.dp),
                    )
                }
                Column(
                    modifier = Modifier.weight(1f),
                    verticalArrangement = Arrangement.spacedBy(2.dp),
                ) {
                    Text(
                        text = opt.title,
                        style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.SemiBold),
                        color = c.ink,
                    )
                    Text(
                        text = opt.subtitle,
                        style = MaterialTheme.typography.labelMedium,
                        color = c.ink3,
                    )
                }
            }
        }
    }
}

@Composable
private fun CanvasEmptySheetContent(
    onOpenChat: () -> Unit,
) {
    val c = LocalAuraColors.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .padding(horizontal = 20.dp, vertical = 16.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Text(
            text = "Canvas",
            style = MaterialTheme.typography.titleMedium,
            color = c.ink,
        )
        Text(
            text = "Interactive checklists, charts, and live workspace panels created by Aura will appear here.",
            style = MaterialTheme.typography.bodyMedium,
            color = c.ink2,
        )
        AuraActionButton(
            label = "Back to Chat",
            variant = AuraButtonVariant.Primary,
            fullWidth = true,
            onClick = onOpenChat,
        )
    }
}

@Composable
private fun SessionActionsSheetContent(
    session: SessionSummary,
    onMoveToProject: () -> Unit,
    onRename: () -> Unit,
    onFork: () -> Unit,
    onDelete: () -> Unit,
) {
    val c = LocalAuraColors.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .padding(start = 20.dp, end = 20.dp, top = 4.dp, bottom = 20.dp),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Text(
            text = session.title.ifBlank { session.id },
            style = MaterialTheme.typography.titleMedium,
            color = c.ink,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
            modifier = Modifier.padding(bottom = 4.dp),
        )
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(min = 52.dp)
                .clip(RoundedCornerShape(AuraRadius.Md))
                .background(c.surface)
                .clickable(role = Role.Button, onClick = onMoveToProject)
                .padding(horizontal = 14.dp, vertical = 12.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Icon(AuraIcons.Folder, contentDescription = null, tint = c.ink, modifier = Modifier.size(18.dp))
            Text("Move to Project…", style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.SemiBold), color = c.ink)
        }
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(min = 52.dp)
                .clip(RoundedCornerShape(AuraRadius.Md))
                .background(c.surface)
                .clickable(role = Role.Button, onClick = onRename)
                .padding(horizontal = 14.dp, vertical = 12.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Icon(AuraIcons.RenamePencil, contentDescription = null, tint = c.ink, modifier = Modifier.size(18.dp))
            Text("Rename", style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.SemiBold), color = c.ink)
        }
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(min = 52.dp)
                .clip(RoundedCornerShape(AuraRadius.Md))
                .background(c.surface)
                .clickable(role = Role.Button, onClick = onFork)
                .padding(horizontal = 14.dp, vertical = 12.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Icon(AuraIcons.GitBranch, contentDescription = null, tint = c.ink, modifier = Modifier.size(18.dp))
            Text("Fork", style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.SemiBold), color = c.ink)
        }
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(min = 52.dp)
                .clip(RoundedCornerShape(AuraRadius.Md))
                .background(c.dangerBg)
                .clickable(role = Role.Button, onClick = onDelete)
                .padding(horizontal = 14.dp, vertical = 12.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            Icon(AuraIcons.Trash, contentDescription = null, tint = c.danger, modifier = Modifier.size(18.dp))
            Text("Delete", style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.SemiBold), color = c.danger)
        }
    }
}

@Composable
private fun MoveSessionToProjectSheetContent(
    session: SessionSummary,
    projects: List<ProjectSummary>,
    onSelectProject: (String?) -> Unit,
    onCreateProject: () -> Unit,
) {
    val c = LocalAuraColors.current
    val activeProjects = remember(projects) { sortProjectsForDisplay(projects.filter { !it.archived }) }
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .padding(start = 20.dp, end = 20.dp, top = 4.dp, bottom = 20.dp)
            .navigationBarsPadding(),
        verticalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        Row(
            modifier = Modifier.fillMaxWidth(),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.CenterVertically,
        ) {
            Text("Move to Project", style = MaterialTheme.typography.titleMedium, color = c.ink)
            AuraActionButton(
                label = "New Project",
                variant = AuraButtonVariant.Subtle,
                dense = true,
                onClick = onCreateProject,
            )
        }
        val isGeneral = session.projectId.isNullOrBlank()
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(min = 52.dp)
                .clip(RoundedCornerShape(AuraRadius.Md))
                .background(if (isGeneral) c.surface2 else c.surface)
                .border(1.dp, if (isGeneral) c.ink else c.hairline, RoundedCornerShape(AuraRadius.Md))
                .clickable(role = Role.RadioButton) { onSelectProject(null) }
                .padding(horizontal = 14.dp, vertical = 10.dp),
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            Icon(AuraIcons.Sparkles, contentDescription = null, tint = c.ink2, modifier = Modifier.size(17.dp))
            Column(modifier = Modifier.weight(1f)) {
                Text("General", style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.SemiBold), color = c.ink)
                Text("Unscoped daily chats", style = MaterialTheme.typography.labelSmall, color = c.ink3)
            }
            if (isGeneral) {
                Icon(AuraIcons.Check, contentDescription = "Selected", tint = c.ok, modifier = Modifier.size(16.dp))
            }
        }
        LazyColumn(
            modifier = Modifier
                .fillMaxWidth()
                .heightIn(max = 360.dp),
            verticalArrangement = Arrangement.spacedBy(6.dp),
        ) {
            items(activeProjects, key = { it.id }) { proj ->
                val selected = session.projectId == proj.id
                val accent = projectAccentColor(proj.color, c.isDark) ?: c.ink2
                Row(
                    modifier = Modifier
                        .fillMaxWidth()
                        .heightIn(min = 52.dp)
                        .clip(RoundedCornerShape(AuraRadius.Md))
                        .background(if (selected) c.surface2 else c.surface)
                        .border(1.dp, if (selected) c.ink else c.hairline, RoundedCornerShape(AuraRadius.Md))
                        .clickable(role = Role.RadioButton) { onSelectProject(proj.id) }
                        .padding(horizontal = 14.dp, vertical = 10.dp),
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(10.dp),
                ) {
                    Icon(projectIconVector(proj.icon), contentDescription = null, tint = accent, modifier = Modifier.size(17.dp))
                    Column(modifier = Modifier.weight(1f)) {
                        Text(
                            text = proj.name.ifBlank { proj.slug.ifBlank { "Project" } },
                            style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.SemiBold),
                            color = c.ink,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                        Text(
                            text = proj.hostBadgeLabel ?: "0 folders",
                            style = MaterialTheme.typography.labelSmall,
                            color = c.ink3,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                    if (selected) {
                        Icon(AuraIcons.Check, contentDescription = "Selected", tint = c.ok, modifier = Modifier.size(16.dp))
                    }
                }
            }
        }
    }
}

@Composable
private fun ConfirmDeleteSessionSheetContent(
    title: String,
    body: String,
    confirmLabel: String,
    onCancel: () -> Unit,
    onConfirm: () -> Unit,
) {
    val c = LocalAuraColors.current
    val haptics = LocalHapticFeedback.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .padding(start = 20.dp, end = 20.dp, top = 4.dp, bottom = 20.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Text(text = title, style = MaterialTheme.typography.titleMedium, color = c.ink)
        Text(text = body, style = MaterialTheme.typography.bodyMedium, color = c.ink2)
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(top = 4.dp),
            horizontalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            Box(
                modifier = Modifier
                    .weight(1f)
                    .height(48.dp)
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.surface)
                    .border(1.dp, c.hairlineStrong, RoundedCornerShape(AuraRadius.Md))
                    .clickable(role = Role.Button, onClick = onCancel),
                contentAlignment = Alignment.Center,
            ) {
                Text("Cancel", style = MaterialTheme.typography.bodyMedium, color = c.ink2)
            }
            Box(
                modifier = Modifier
                    .weight(1f)
                    .height(48.dp)
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.dangerBg)
                    .border(1.dp, c.danger.copy(alpha = 0.35f), RoundedCornerShape(AuraRadius.Md))
                    .clickable(role = Role.Button) {
                        haptics.performHapticFeedback(HapticFeedbackType.LongPress)
                        onConfirm()
                    },
                contentAlignment = Alignment.Center,
            ) {
                Text(
                    text = confirmLabel,
                    style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.SemiBold),
                    color = c.danger,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                    modifier = Modifier.padding(horizontal = 8.dp),
                )
            }
        }
    }
}

@Composable
private fun ConfirmSignOutSheetContent(
    onCancel: () -> Unit,
    onConfirmSignOut: () -> Unit,
) {
    val c = LocalAuraColors.current
    val haptics = LocalHapticFeedback.current

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .padding(start = 20.dp, end = 20.dp, top = 4.dp, bottom = 20.dp),
        verticalArrangement = Arrangement.spacedBy(12.dp),
    ) {
        Row(
            verticalAlignment = Alignment.CenterVertically,
            horizontalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            Box(
                modifier = Modifier
                    .size(36.dp)
                    .clip(RoundedCornerShape(10.dp))
                    .background(c.dangerBg),
                contentAlignment = Alignment.Center,
            ) {
                Icon(
                    AuraIcons.AlertTriangle,
                    contentDescription = null,
                    tint = c.danger,
                    modifier = Modifier.size(19.dp),
                )
            }
            Text(
                text = "Sign out & wipe cache?",
                style = MaterialTheme.typography.titleMedium,
                color = c.ink,
            )
        }
        Text(
            text = "This clears your local encrypted conversation cache, device credentials, and hardware unlock key. You will need to pair this device again to reconnect.",
            style = MaterialTheme.typography.bodyMedium,
            color = c.ink2,
        )
        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(top = 4.dp),
            horizontalArrangement = Arrangement.spacedBy(10.dp),
        ) {
            Box(
                modifier = Modifier
                    .weight(1f)
                    .height(48.dp)
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.surface)
                    .border(1.dp, c.hairlineStrong, RoundedCornerShape(AuraRadius.Md))
                    .clickable(role = Role.Button, onClick = onCancel),
                contentAlignment = Alignment.Center,
            ) {
                Text("Cancel", style = MaterialTheme.typography.bodyMedium, color = c.ink2)
            }
            Box(
                modifier = Modifier
                    .weight(1f)
                    .height(48.dp)
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.dangerBg)
                    .border(1.dp, c.danger.copy(alpha = 0.35f), RoundedCornerShape(AuraRadius.Md))
                    .clickable(role = Role.Button) {
                        haptics.performHapticFeedback(HapticFeedbackType.LongPress)
                        onConfirmSignOut()
                    },
                contentAlignment = Alignment.Center,
            ) {
                Text(
                    text = "Sign Out & Wipe",
                    style = MaterialTheme.typography.bodyMedium.copy(fontWeight = FontWeight.SemiBold),
                    color = c.danger,
                )
            }
        }
    }
}

@Composable
private fun CrashReportSheetContent(
    report: String,
    onCopy: () -> Unit,
    onDismiss: () -> Unit,
) {
    val c = LocalAuraColors.current
    val monoFont = LocalAuraMonoFont.current
    Column(
        modifier = Modifier
            .fillMaxWidth()
            .padding(start = 20.dp, end = 20.dp, top = 4.dp, bottom = 20.dp),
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
                .clip(RoundedCornerShape(AuraRadius.Md))
                .background(c.surface)
                .border(1.dp, c.hairline, RoundedCornerShape(AuraRadius.Md))
                .verticalScroll(rememberScrollState())
                .padding(12.dp),
        ) {
            Text(
                text = report,
                fontFamily = monoFont,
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
                    .height(48.dp)
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.surface)
                    .border(1.dp, c.hairlineStrong, RoundedCornerShape(AuraRadius.Md))
                    .clickable(role = Role.Button, onClick = onDismiss),
                contentAlignment = Alignment.Center,
            ) {
                Text("Dismiss", style = MaterialTheme.typography.bodyMedium, color = c.ink2)
            }
            Box(
                modifier = Modifier
                    .weight(1f)
                    .height(48.dp)
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.primaryBg)
                    .clickable(role = Role.Button, onClick = onCopy),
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

@Composable
private fun RenameSessionSheetContent(
    session: SessionSummary,
    onDismiss: () -> Unit,
    onSave: (String) -> Unit,
) {
    val c = LocalAuraColors.current
    var text by remember(session.id) { mutableStateOf(session.title) }
    val valid = text.trim().isNotEmpty()
    val submit = {
        if (valid) onSave(text.trim())
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .padding(start = 20.dp, end = 20.dp, top = 4.dp, bottom = 20.dp),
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
                keyboardOptions = KeyboardOptions(imeAction = ImeAction.Done),
                keyboardActions = KeyboardActions(onDone = { submit() }),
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
                    .height(48.dp)
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(c.surface)
                    .border(1.dp, c.hairlineStrong, RoundedCornerShape(AuraRadius.Md))
                    .clickable(role = Role.Button, onClick = onDismiss),
                contentAlignment = Alignment.Center,
            ) {
                Text("Cancel", style = MaterialTheme.typography.bodyMedium, color = c.ink2)
            }
            Box(
                modifier = Modifier
                    .weight(1f)
                    .height(48.dp)
                    .clip(RoundedCornerShape(AuraRadius.Md))
                    .background(if (valid) c.primaryBg else c.surface2)
                    .clickable(enabled = valid, role = Role.Button) { submit() },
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

@Composable
private fun CanvasInspectorSheetContent(
    panel: CanvasPanel,
    tabs: List<CanvasPanel>,
    personas: List<PersonaSummary>,
    busy: Boolean,
    onSelectTab: (String) -> Unit,
    onToggleChecklist: (checklistId: String, itemId: String, checked: Boolean) -> Unit,
    onTriggerPrompt: (buttonId: String) -> Unit,
    onInteract: (panelVersion: Long, actionId: String, payload: JsonObject, bridgeNonce: String?) -> Unit,
    onDismissPanel: () -> Unit,
    onCloseSheet: () -> Unit,
    onCopyText: (String) -> Unit,
) {
    val c = LocalAuraColors.current
    val haptics = LocalHapticFeedback.current
    val personaName = remember(panel.agentId, personas) {
        val cleanId = panel.agentId.ifBlank { "main" }
        personas.firstOrNull { it.id.equals(cleanId, ignoreCase = true) }?.displayName()
            ?: defaultPersonaDisplayName(cleanId)
    }
    val statusLabel = remember(panel.status) {
        panel.status.ifBlank { "active" }.replaceFirstChar { it.uppercase() }
    }
    val kindLabel = remember(panel.kind) {
        panel.kind.ifBlank { "status" }.replaceFirstChar { it.uppercase() }
    }

    Column(
        modifier = Modifier
            .fillMaxWidth()
            .fillMaxHeight(0.75f),
    ) {
        if (tabs.size > 1) {
            AuraTabStrip(
                tabs = tabs.map { tab ->
                    AuraTabItem(
                        id = tab.id,
                        label = tab.title.ifBlank { tab.kind.replaceFirstChar { it.uppercase() } },
                    )
                },
                selected = panel.id,
                onSelect = { tabId ->
                    if (tabId != panel.id) {
                        haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                        onSelectTab(tabId)
                    }
                },
                contentPadding = PaddingValues(horizontal = 20.dp),
            )
        }

        Row(
            modifier = Modifier
                .fillMaxWidth()
                .padding(start = 20.dp, end = 12.dp, top = 6.dp, bottom = 10.dp),
            horizontalArrangement = Arrangement.SpaceBetween,
            verticalAlignment = Alignment.Top,
        ) {
            Column(
                modifier = Modifier
                    .weight(1f)
                    .padding(end = 8.dp),
                verticalArrangement = Arrangement.spacedBy(4.dp),
            ) {
                Row(
                    verticalAlignment = Alignment.CenterVertically,
                    horizontalArrangement = Arrangement.spacedBy(6.dp),
                ) {
                    Row(
                        modifier = Modifier
                            .clip(RoundedCornerShape(99.dp))
                            .background(c.surface)
                            .border(1.dp, c.hairline, RoundedCornerShape(99.dp))
                            .padding(horizontal = 8.dp, vertical = 3.dp),
                        verticalAlignment = Alignment.CenterVertically,
                        horizontalArrangement = Arrangement.spacedBy(5.dp),
                    ) {
                        CanvasStatusDot(status = panel.status, sizeDp = 6f)
                        Text(
                            text = "$kindLabel · $statusLabel",
                            style = MaterialTheme.typography.labelSmall.copy(fontSize = 10.5.sp),
                            color = canvasStatusColor(panel.status, c),
                        )
                    }
                    Box(
                        modifier = Modifier
                            .clip(RoundedCornerShape(99.dp))
                            .background(c.surface)
                            .border(1.dp, c.hairline, RoundedCornerShape(99.dp))
                            .padding(horizontal = 8.dp, vertical = 3.dp),
                    ) {
                        Text(
                            text = personaName,
                            style = MaterialTheme.typography.labelSmall.copy(
                                fontSize = 10.5.sp,
                                fontWeight = FontWeight.Medium,
                            ),
                            color = c.ink3,
                            maxLines = 1,
                            overflow = TextOverflow.Ellipsis,
                        )
                    }
                }
                Text(
                    text = panel.title.ifBlank { kindLabel },
                    style = MaterialTheme.typography.titleMedium,
                    color = c.ink,
                )
                if (panel.subtitle.isNotBlank()) {
                    Text(
                        text = panel.subtitle,
                        style = MaterialTheme.typography.bodyMedium,
                        color = c.ink2,
                    )
                }
            }

            Row(
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.spacedBy(2.dp),
            ) {
                AuraActionButton(
                    label = "Dismiss",
                    variant = AuraButtonVariant.Subtle,
                    dense = true,
                    enabled = !busy,
                    onClick = {
                        haptics.performHapticFeedback(HapticFeedbackType.TextHandleMove)
                        onDismissPanel()
                    },
                )
                IconButton(onClick = onCloseSheet, modifier = Modifier.size(48.dp)) {
                    Icon(
                        imageVector = AuraIcons.Close,
                        contentDescription = "Close canvas",
                        tint = c.ink2,
                        modifier = Modifier.size(19.dp),
                    )
                }
            }
        }

        HorizontalDivider(color = c.hairline)

        Column(
            modifier = Modifier
                .fillMaxWidth()
                .weight(1f)
                .verticalScroll(rememberScrollState())
                .padding(horizontal = 20.dp, vertical = 16.dp),
        ) {
            CanvasPanelContent(
                panel = panel,
                busy = busy,
                onToggleChecklist = onToggleChecklist,
                onTriggerPrompt = onTriggerPrompt,
                onDismissPanel = onDismissPanel,
                onCopyText = onCopyText,
                onInteract = onInteract,
            )
        }
    }
}
