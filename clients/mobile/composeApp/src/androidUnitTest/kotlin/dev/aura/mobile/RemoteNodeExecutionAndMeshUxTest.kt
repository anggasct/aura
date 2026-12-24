package dev.aura.mobile

import com.google.zxing.BinaryBitmap
import com.google.zxing.MultiFormatReader
import com.google.zxing.RGBLuminanceSource
import com.google.zxing.common.HybridBinarizer
import dev.aura.mobile.domain.ApprovalCoordinator
import dev.aura.mobile.domain.OutboxCoordinator
import dev.aura.mobile.domain.PairingCoordinator
import dev.aura.mobile.domain.RevocationCoordinator
import dev.aura.mobile.network.AuraApiClient
import dev.aura.mobile.network.AuraRealtimeClient
import dev.aura.mobile.network.RealtimeConnectionState
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.ClarificationView
import dev.aura.mobile.protocol.HubFrame
import dev.aura.mobile.protocol.IssuePairCodeRequest
import dev.aura.mobile.protocol.NodePresenceChangedPayload
import dev.aura.mobile.protocol.NodeResumeRequest
import dev.aura.mobile.protocol.NodeTargetItem
import dev.aura.mobile.protocol.NodeWorkspaceSummary
import dev.aura.mobile.protocol.PairedDeviceItem
import dev.aura.mobile.protocol.ProjectFolderSummary
import dev.aura.mobile.protocol.ProjectSummary
import dev.aura.mobile.protocol.SessionSummary
import dev.aura.mobile.protocol.TurnEvent
import dev.aura.mobile.protocol.UnlockProof
import dev.aura.mobile.security.DevicePublicKey
import dev.aura.mobile.security.HardwareKeyStore
import dev.aura.mobile.security.PairedDeviceState
import dev.aura.mobile.security.SecureCredentialStore
import dev.aura.mobile.security.UnlockSignature
import dev.aura.mobile.storage.AuraLocalStore
import dev.aura.mobile.storage.OutboxMessage
import dev.aura.mobile.storage.OutboxState
import dev.aura.mobile.ui.components.IsoQrEncoder
import dev.aura.mobile.ui.components.TurnOverrideKind
import dev.aura.mobile.ui.components.buildActiveOverrideChips
import dev.aura.mobile.ui.components.encodeQrMatrix
import dev.aura.mobile.ui.components.hasActiveTurnOverrides
import dev.aura.mobile.ui.screens.WorkspaceHubState
import dev.aura.mobile.ui.screens.WorkspaceModuleId
import dev.aura.mobile.ui.screens.buildWorkspaceHubItems
import dev.aura.mobile.ui.screens.buildWorkspaceHubState
import dev.aura.mobile.ui.screens.findDuplicateDeviceNames
import dev.aura.mobile.ui.screens.formatDisambiguatedDeviceTitle
import dev.aura.mobile.ui.screens.formatPairingCountdown
import dev.aura.mobile.ui.screens.mergeUnifiedDeviceNodes
import dev.aura.mobile.ui.state.AddNodeRoleOption
import dev.aura.mobile.ui.state.AppRoute
import dev.aura.mobile.ui.state.AuraAppController
import dev.aura.mobile.ui.state.AuraUiState
import dev.aura.mobile.ui.state.ProjectTargetStatus
import dev.aura.mobile.ui.state.SettingsDestinationId
import dev.aura.mobile.ui.state.applyNodePresenceChanged
import dev.aura.mobile.ui.state.buildSettingsNavigationDestinations
import dev.aura.mobile.ui.state.defaultBackRouteFor
import dev.aura.mobile.ui.state.parseApprovalTargetMetadata
import dev.aura.mobile.ui.state.resolveActiveProjectTargetState
import dev.aura.mobile.ui.state.resolveBackRoute
import io.ktor.client.engine.mock.MockEngine
import io.ktor.client.engine.mock.MockEngineConfig
import io.ktor.client.engine.mock.MockRequestHandleScope
import io.ktor.client.engine.mock.respond
import io.ktor.client.request.HttpRequestData
import io.ktor.content.TextContent
import io.ktor.http.ContentType
import io.ktor.http.HttpHeaders
import io.ktor.http.HttpStatusCode
import io.ktor.http.headersOf
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.ExperimentalCoroutinesApi
import kotlinx.coroutines.test.UnconfinedTestDispatcher
import kotlinx.coroutines.test.runCurrent
import kotlinx.coroutines.test.runTest
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test

@OptIn(ExperimentalCoroutinesApi::class)
class RemoteNodeExecutionAndMeshUxTest {

    @Test
    fun workspaceHubAndSettingsHaveZeroNavigationOverlap() {
        val workspaceModuleNames = WorkspaceModuleId.entries.map { it.name }.toSet()
        val settingsOnlyNames = setOf(
            "MESH_SYNC",
            "INTEGRATIONS",
            "REVIEWER_SAFETY",
            "FIDUCIARY_CENTER",
            "PRIVACY_EDGE",
        )
        for (forbidden in settingsOnlyNames) {
            assertFalse("$forbidden must not exist in WorkspaceModuleId", forbidden in workspaceModuleNames)
        }
        assertEquals(
            setOf(
                WorkspaceModuleId.LIVE_AGENTS,
                WorkspaceModuleId.PLUGINS_HUB,
                WorkspaceModuleId.LIVE_CANVAS,
                WorkspaceModuleId.OPERATIONS_HUB,
                WorkspaceModuleId.ACTIVE_NODES,
                WorkspaceModuleId.ASTRAL_REMOTE,
                WorkspaceModuleId.SMART_HOME,
                WorkspaceModuleId.HEALTH_EVOLUTION,
            ),
            WorkspaceModuleId.entries.toSet(),
        )

        val settingsDestinations = buildSettingsNavigationDestinations()
        assertEquals(settingsDestinations.size, settingsDestinations.toSet().size)
        assertTrue(SettingsDestinationId.DEVICES_AND_NODES in settingsDestinations)
        assertTrue(SettingsDestinationId.MESH_SYNC in settingsDestinations)
        assertTrue(SettingsDestinationId.REVIEWER_SAFETY in settingsDestinations)
        assertTrue(SettingsDestinationId.FIDUCIARY_CENTER in settingsDestinations)
        assertTrue(SettingsDestinationId.PRIVACY_EDGE in settingsDestinations)
        assertTrue(SettingsDestinationId.INTEGRATIONS in settingsDestinations)

        val hubItems = buildWorkspaceHubItems(
            WorkspaceHubState(
                showLiveAgents = true,
                showLiveCanvas = true,
                showOperationsHub = true,
                showActiveNodes = true,
                onlineNodesCount = 1,
                totalNodesCount = 2,
                showSmartHome = true,
                showHealthEvolution = true,
            ),
        )
        val hubNames = hubItems.map { it.id.name }.toSet()
        val settingsNames = settingsDestinations.map { it.name }.toSet()
        assertTrue(hubNames.intersect(settingsNames).isEmpty())
    }

    @Test
    fun backNavigationReturnsToCanonicalParentRoute() {
        assertEquals(AppRoute.WORKSPACE_HUB, defaultBackRouteFor(AppRoute.LIVE_AGENTS))
        assertEquals(AppRoute.WORKSPACE_HUB, defaultBackRouteFor(AppRoute.OPERATIONS))
        assertEquals(AppRoute.WORKSPACE_HUB, defaultBackRouteFor(AppRoute.ACTIVE_NODES))
        assertEquals(AppRoute.WORKSPACE_HUB, defaultBackRouteFor(AppRoute.SMART_HOME))
        assertEquals(AppRoute.WORKSPACE_HUB, defaultBackRouteFor(AppRoute.HEALTH_EVOLUTION))

        assertEquals(AppRoute.SETTINGS, defaultBackRouteFor(AppRoute.DEVICES_AND_NODES))
        assertEquals(AppRoute.SETTINGS, defaultBackRouteFor(AppRoute.MESH_SYNC))
        assertEquals(AppRoute.SETTINGS, defaultBackRouteFor(AppRoute.CONFIG_CONTROL))
        assertEquals(AppRoute.SETTINGS, defaultBackRouteFor(AppRoute.REVIEWER_SAFETY))
        assertEquals(AppRoute.SETTINGS, defaultBackRouteFor(AppRoute.FIDUCIARY_CENTER))
        assertEquals(AppRoute.SETTINGS, defaultBackRouteFor(AppRoute.PRIVACY_EDGE))
        assertEquals(AppRoute.SETTINGS, defaultBackRouteFor(AppRoute.INTEGRATIONS))

        assertEquals(AppRoute.CHAT, resolveBackRoute(AppRoute.LIVE_AGENTS, AppRoute.CHAT))
        assertEquals(AppRoute.WORKSPACE_HUB, resolveBackRoute(AppRoute.LIVE_AGENTS, AppRoute.WORKSPACE_HUB))
        assertEquals(AppRoute.SETTINGS, resolveBackRoute(AppRoute.MESH_SYNC, null))
        assertEquals(AppRoute.SETTINGS, resolveBackRoute(AppRoute.MESH_SYNC, AppRoute.MESH_SYNC))
        assertEquals(AppRoute.SETTINGS, resolveBackRoute(AppRoute.FIDUCIARY_CENTER, AppRoute.FIDUCIARY_CENTER))
    }

    @Test
    fun turnControlsTargetPickerIdleZeroChipsAndFailClosedOfflineState() {
        val onlineMac = NodeTargetItem(
            deviceId = "dev_macbook01",
            name = "MacBook Pro",
            deviceRole = "executor",
            osPlatform = "darwin",
            online = true,
            remoteExecEnabled = true,
            panicHalted = false,
            sandboxPosture = "host_os_core",
            workspaces = listOf(
                NodeWorkspaceSummary(
                    alias = "aura",
                    label = "Aura Repo",
                    rootPath = "/Users/owner/aura",
                    ownerEnabled = true,
                ),
            ),
        )
        val macProject = ProjectSummary(
            id = "proj_mac",
            slug = "mac-aura",
            name = "Aura Mac",
            hostKind = ProjectSummary.HOST_NODE,
            deviceId = "dev_macbook01",
            deviceName = "MacBook Pro",
            online = true,
            folders = listOf(
                ProjectFolderSummary(
                    id = "fld_1",
                    alias = "aura",
                    location = ProjectFolderSummary.LOCATION_NODE,
                    deviceId = "dev_macbook01",
                    workspaceAlias = "aura",
                    isPrimary = true,
                ),
            ),
        )

        assertFalse(hasActiveTurnOverrides(null, null, null))
        assertTrue(buildActiveOverrideChips(null, null, null).isEmpty())

        val onlineResolved = resolveActiveProjectTargetState("proj_mac", listOf(macProject), listOf(onlineMac))
        assertEquals(ProjectTargetStatus.NODE_ONLINE, onlineResolved.status)
        assertFalse(onlineResolved.sendBlocked)
        assertNull(onlineResolved.blockReason)
        assertEquals("Aura Mac", onlineResolved.pillLabel)

        val offlineList = applyNodePresenceChanged(
            listOf(onlineMac),
            NodePresenceChangedPayload(
                deviceId = "dev_macbook01",
                name = "MacBook Pro",
                deviceRole = "executor",
                online = false,
                remoteExecEnabled = true,
                panicHalted = false,
            ),
        )
        val offlineResolved = resolveActiveProjectTargetState("proj_mac", listOf(macProject), offlineList)
        assertEquals(ProjectTargetStatus.NODE_OFFLINE, offlineResolved.status)
        assertTrue(offlineResolved.sendBlocked)
        assertEquals("MacBook Pro · Offline", offlineResolved.pillBadge)
        assertNotNull(offlineResolved.blockReason)

        val haltedList = applyNodePresenceChanged(
            listOf(onlineMac),
            NodePresenceChangedPayload(
                deviceId = "dev_macbook01",
                name = "MacBook Pro",
                deviceRole = "executor",
                online = true,
                remoteExecEnabled = true,
                panicHalted = true,
            ),
        )
        val haltedResolved = resolveActiveProjectTargetState("proj_mac", listOf(macProject), haltedList)
        assertEquals(ProjectTargetStatus.NODE_HALTED, haltedResolved.status)
        assertTrue(haltedResolved.sendBlocked)
        assertEquals("MacBook Pro · Halted", haltedResolved.pillBadge)

        val generalResolved = resolveActiveProjectTargetState(null, listOf(macProject), offlineList)
        assertEquals(ProjectTargetStatus.GENERAL, generalResolved.status)
        assertFalse(generalResolved.sendBlocked)
        assertEquals("General", generalResolved.pillLabel)
    }

    @Test
    fun addNodeWizardIssuesRoleBoundPairCodesAndRendersQr() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val issuedRequests = mutableListOf<IssuePairCodeRequest>()

        val (controller, _, _) = createController(backgroundScope, dispatcher) { req ->
            when {
                req.url.encodedPath == "/v1/app/pair/code" -> {
                    val bodyText = (req.body as TextContent).text
                    val parsed = AuraWireJson.decodeFromString(IssuePairCodeRequest.serializer(), bodyText)
                    issuedRequests.add(parsed)
                    val meshFlag = if (parsed.includeMesh) "1" else "0"
                    respondJson(
                        """
                        {
                          "code": "ABCD-EFGH-1234",
                          "uri": "aura://pair?url=https%3A%2F%2Faura.example.com&code=ABCD-EFGH-1234&fp=sha256:abcd&role=${parsed.requestedRole}&mesh=$meshFlag",
                          "cli_command": "aura node pair --role ${parsed.requestedRole} --uri 'aura://pair?code=ABCD-EFGH-1234'",
                          "requested_role": "${parsed.requestedRole}",
                          "include_mesh": ${parsed.includeMesh},
                          "fingerprint": "sha256:abcd1234",
                          "expires_at": "2026-12-20T12:00:00Z"
                        }
                        """.trimIndent(),
                        HttpStatusCode.Created,
                    )
                }
                else -> defaultMockResponse(req)
            }
        }
        controller.start()
        runCurrent()

        controller.openAddNodeWizard(AddNodeRoleOption.EXECUTOR)
        controller.updateAddNodeSuggestedName("MacBook Pro")
        controller.issueNodePairCode()
        runCurrent()

        assertEquals(1, issuedRequests.size)
        assertEquals("executor", issuedRequests[0].requestedRole)
        assertFalse(issuedRequests[0].includeMesh)
        assertEquals("MacBook Pro", issuedRequests[0].suggestedName)

        val execIssued = controller.state.value.addNodeWizard.issuedCode
        assertNotNull(execIssued)
        assertEquals("ABCD-EFGH-1234", execIssued!!.code)
        assertTrue(execIssued.cliCommand.contains("aura node pair --role executor"))
        val qrMatrix = encodeQrMatrix(execIssued.uri)
        assertNotNull(qrMatrix)
        assertTrue(qrMatrix!!.size >= 21)

        val isoMatrix = IsoQrEncoder.encode(execIssued.uri)
        assertNotNull(isoMatrix)
        val scale = 4
        val w = isoMatrix!!.size * scale
        val pixels = IntArray(w * w)
        for (y in 0 until w) {
            for (x in 0 until w) {
                pixels[y * w + x] = if (isoMatrix.get(x / scale, y / scale)) 0xFF000000.toInt() else 0xFFFFFFFF.toInt()
            }
        }
        val decoded = MultiFormatReader().decode(BinaryBitmap(HybridBinarizer(RGBLuminanceSource(w, w, pixels))))
        assertEquals(execIssued.uri, decoded.text)

        controller.openAddNodeWizard(AddNodeRoleOption.STANDALONE_MESH)
        assertEquals(AddNodeRoleOption.STANDALONE_MESH, controller.state.value.addNodeWizard.selectedRole)
        controller.issueNodePairCode()
        runCurrent()

        assertEquals(2, issuedRequests.size)
        assertEquals("standalone", issuedRequests[1].requestedRole)
        assertTrue(issuedRequests[1].includeMesh)
        assertTrue(controller.state.value.addNodeWizard.issuedCode!!.includeMesh)

        controller.openAddNodeWizard(AddNodeRoleOption.COMPANION)
        assertEquals(AddNodeRoleOption.COMPANION, controller.state.value.addNodeWizard.selectedRole)
        assertTrue(AddNodeRoleOption.COMPANION.title.contains("Browser"))
        assertTrue(AddNodeRoleOption.COMPANION.description.contains("Web browser"))
        controller.updateAddNodeSuggestedName("Work Laptop Browser")
        controller.issueNodePairCode()
        runCurrent()

        assertEquals(3, issuedRequests.size)
        assertEquals("companion", issuedRequests[2].requestedRole)
        assertFalse(issuedRequests[2].includeMesh)
        assertEquals("Work Laptop Browser", issuedRequests[2].suggestedName)

        val dupMerged = mergeUnifiedDeviceNodes(
            nodeTargets = emptyList(),
            pairedDevices = listOf(
                PairedDeviceItem(
                    id = "dev_aaa111222333",
                    name = "Xiaomi 2506BPN68G",
                    platform = "android",
                    capabilities = listOf("chat", "approvals"),
                    status = "active",
                ),
                PairedDeviceItem(
                    id = "dev_bbb444555666",
                    name = "Xiaomi 2506BPN68G",
                    platform = "android",
                    capabilities = listOf("chat", "approvals"),
                    status = "active",
                ),
                PairedDeviceItem(
                    id = "dev_ccc777888999",
                    name = "Laptop Browser",
                    platform = "web",
                    capabilities = listOf("chat"),
                    status = "active",
                ),
            ),
        )
        val duplicateNames = findDuplicateDeviceNames(dupMerged)
        assertEquals(setOf("xiaomi 2506bpn68g"), duplicateNames)
        assertEquals("Xiaomi 2506BPN68G · #222333", formatDisambiguatedDeviceTitle(dupMerged[0], duplicateNames))
        assertEquals("Xiaomi 2506BPN68G · #555666", formatDisambiguatedDeviceTitle(dupMerged[1], duplicateNames))
        assertEquals("Laptop Browser", formatDisambiguatedDeviceTitle(dupMerged[2], duplicateNames))

        assertEquals("4:05 remaining", formatPairingCountdown(245_000L))
        assertEquals("Expired", formatPairingCountdown(0L))
    }

    @Test
    fun controllerRoutesExecutionTargetFailsClosedOnOfflineAndHandlesPanicResume() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val patchedBodies = mutableListOf<String>()
        val sentMessageBodies = mutableListOf<String>()
        val calledPaths = mutableListOf<String>()
        val signedPayloads = mutableListOf<String>()
        val resumeBodies = mutableListOf<JsonObject>()
        var forceOfflineConflict = false
        var failResumePreview = false
        val reqDigest = "1".repeat(64)
        val prevDigest = "2".repeat(64)
        val serverNonce = "a".repeat(32)

        val (controller, realtime, _) = createController(
            scope = backgroundScope,
            dispatcher = dispatcher,
            onSign = { bytes -> signedPayloads.add(bytes.decodeToString()) },
        ) { req ->
            calledPaths.add("${req.method.value} ${req.url.encodedPath}")
            when {
                req.url.encodedPath == "/v1/app/node/targets" -> respondJson(
                    """
                    {
                      "targets": [
                        {
                          "device_id": "dev_linuxbox1",
                          "name": "Linux Dev",
                          "device_role": "executor",
                          "os_platform": "linux",
                          "online": true,
                          "remote_exec_enabled": true,
                          "panic_halted": false,
                          "sandbox_posture": "linux_landlock",
                          "manifest_drift": false,
                          "last_heartbeat_at": "2026-12-20T10:00:00Z",
                          "mesh_node_id": "",
                          "mesh_status": "",
                          "approved_capabilities": ["remote.workspace_read", "remote.exec"],
                          "workspaces": [
                            {
                              "workspace_alias": "aura",
                              "label": "Aura",
                              "root_path": "/home/owner/aura",
                              "read_only": false,
                              "sandbox_posture": "linux_landlock",
                              "owner_enabled": true
                            },
                            {
                              "workspace_alias": "notes",
                              "label": "Notes",
                              "root_path": "/home/owner/notes",
                              "read_only": true,
                              "sandbox_posture": "linux_landlock",
                              "owner_enabled": false
                            }
                          ]
                        }
                      ]
                    }
                    """.trimIndent(),
                )
                req.url.encodedPath == "/v1/app/projects" -> respondJson(
                    """
                    {
                      "projects": [
                        {
                          "id": "proj_linux_aura",
                          "slug": "linux-aura",
                          "name": "Linux Aura",
                          "host_kind": "node",
                          "device_id": "dev_linuxbox1",
                          "device_name": "Linux Dev",
                          "online": true,
                          "manifest_drift": false,
                          "folders": [
                            {
                              "id": "fld_1",
                              "alias": "aura",
                              "location": "node",
                              "device_id": "dev_linuxbox1",
                              "workspace_alias": "aura",
                              "read_only": false,
                              "is_primary": true,
                              "sandbox_posture": "linux_landlock",
                              "online": true
                            }
                          ]
                        }
                      ],
                      "general_session_count": 0
                    }
                    """.trimIndent(),
                )
                req.method.value == "POST" && req.url.encodedPath == "/v1/app/sessions" -> respondJson(
                    """{"session":{"id":"main/app/proj1","agent_id":"main","origin":"app","project_id":"proj_linux_aura","project_slug":"linux-aura","project_name":"Linux Aura"}}""",
                    HttpStatusCode.Created,
                )
                req.method.value == "PATCH" && req.url.encodedPath.startsWith("/v1/app/sessions/") -> {
                    patchedBodies.add((req.body as TextContent).text)
                    respondJson("""{"session_id":"main/app/proj1","project_id":null,"updated":true}""")
                }
                req.method.value == "POST" && req.url.encodedPath.endsWith("/messages") -> {
                    sentMessageBodies.add((req.body as TextContent).text)
                    if (forceOfflineConflict) {
                        respondJson(
                            """{"error":{"code":"remote_node_offline","message":"Target node is offline"}}""",
                            HttpStatusCode.Conflict,
                        )
                    } else {
                        respondJson("""{"kind":"turn","turn_id":"t1","session_id":"main/app/abc","state":"accepted"}""")
                    }
                }
                req.url.encodedPath == "/v1/app/operations/nodes.resume/preview" -> {
                    if (failResumePreview) {
                        respondJson("""{"error":{"code":"forbidden","message":"preview denied"}}""", HttpStatusCode.Forbidden)
                    } else {
                        respondJson(
                            """
                            {
                              "operation_id": "nodes.resume",
                              "request_digest": "$reqDigest",
                              "preview_digest": "$prevDigest",
                              "unlock_required": true,
                              "risk": "trust_grant"
                            }
                            """.trimIndent(),
                        )
                    }
                }
                req.url.encodedPath == "/v1/app/operations/nodes.resume/challenge" -> {
                    respondJson(
                        """
                        {
                          "nonce": "$serverNonce",
                          "operation_id": "nodes.resume",
                          "device_id": "dev_mobile01",
                          "request_digest": "$reqDigest",
                          "preview_digest": "$prevDigest",
                          "expires_at": "2026-12-20T12:05:00Z"
                        }
                        """.trimIndent(),
                    )
                }
                req.url.encodedPath == "/v1/app/node/dev_linuxbox1/panic" -> {
                    respondJson("""{"device_id":"dev_linuxbox1","panic_halted":true}""")
                }
                req.url.encodedPath == "/v1/app/node/dev_linuxbox1/resume" -> {
                    val body = AuraWireJson.parseToJsonElement((req.body as TextContent).text).jsonObject
                    resumeBodies.add(body)
                    respondJson("""{"device_id":"dev_linuxbox1","panic_halted":false}""")
                }
                req.url.encodedPath == "/v1/app/node/dev_linuxbox1/workspaces/notes/approve" -> {
                    respondJson("""{"approval_token_id":"tok_ws_1","device_id":"dev_linuxbox1","workspace_alias":"notes","state":"pending"}""", HttpStatusCode.Accepted)
                }
                req.url.encodedPath == "/v1/app/node/dev_linuxbox1/workspaces/aura/disable" -> {
                    respondJson("""{"device_id":"dev_linuxbox1","workspace_alias":"aura","owner_enabled":false}""")
                }
                else -> defaultMockResponse(req)
            }
        }
        realtime.setStateForTest(RealtimeConnectionState.CONNECTED)
        controller.start()
        runCurrent()

        assertEquals(1, controller.state.value.nodeTargets.size)
        assertEquals("Linux Dev", controller.state.value.nodeTargets[0].displayName)

        controller.chatOnNode("dev_linuxbox1", "aura")
        runCurrent()
        assertEquals(AppRoute.CHAT, controller.state.value.route)
        assertEquals("proj_linux_aura", controller.state.value.activeProjectId)

        controller.sendMessage("Run git status")
        runCurrent()
        assertEquals(1, sentMessageBodies.size)
        val sentJson = AuraWireJson.parseToJsonElement(sentMessageBodies[0]).jsonObject
        assertEquals("proj_linux_aura", sentJson["project_id"]?.jsonPrimitive?.contentOrNull)
        assertNull(sentJson["execution_target"])

        controller.handleHubFrame(
            HubFrame(
                stream = "system",
                type = "node.presence.changed",
                payload = AuraWireJson.encodeToJsonElement(
                    NodePresenceChangedPayload.serializer(),
                    NodePresenceChangedPayload(
                        deviceId = "dev_linuxbox1",
                        name = "Linux Dev",
                        deviceRole = "executor",
                        online = false,
                        remoteExecEnabled = true,
                        panicHalted = false,
                    ),
                ),
            ),
        )
        runCurrent()
        assertFalse(controller.state.value.nodeTargets[0].online)

        val beforeBlockedSend = sentMessageBodies.size
        controller.sendMessage("Should not hit Station")
        runCurrent()
        assertEquals(beforeBlockedSend, sentMessageBodies.size)
        assertTrue(controller.state.value.toastIsError)

        controller.handleHubFrame(
            HubFrame(
                stream = "system",
                type = "node.presence.changed",
                payload = AuraWireJson.encodeToJsonElement(
                    NodePresenceChangedPayload.serializer(),
                    NodePresenceChangedPayload(
                        deviceId = "dev_linuxbox1",
                        name = "Linux Dev",
                        deviceRole = "executor",
                        online = true,
                        remoteExecEnabled = true,
                        panicHalted = false,
                    ),
                ),
            ),
        )
        runCurrent()
        forceOfflineConflict = true
        controller.sendMessage("Hits 409 offline")
        runCurrent()
        assertTrue(controller.state.value.toastIsError)
        forceOfflineConflict = false

        controller.panicHaltNode("dev_linuxbox1")
        runCurrent()
        assertTrue(calledPaths.contains("POST /v1/app/node/dev_linuxbox1/panic"))
        assertTrue(controller.state.value.nodeTargets[0].panicHalted)

        failResumePreview = true
        controller.resumeNodeTarget("dev_linuxbox1")
        runCurrent()
        assertTrue(resumeBodies.isEmpty())
        assertTrue(controller.state.value.nodeTargets[0].panicHalted)
        assertTrue(controller.state.value.toastIsError)

        failResumePreview = false
        controller.resumeNodeTarget("dev_linuxbox1")
        runCurrent()
        assertTrue(calledPaths.contains("POST /v1/app/operations/nodes.resume/preview"))
        assertTrue(calledPaths.contains("POST /v1/app/operations/nodes.resume/challenge"))
        assertTrue(calledPaths.contains("POST /v1/app/node/dev_linuxbox1/resume"))
        assertEquals(1, resumeBodies.size)
        assertEquals(reqDigest, resumeBodies[0]["request_digest"]?.jsonPrimitive?.contentOrNull)
        assertEquals(prevDigest, resumeBodies[0]["preview_digest"]?.jsonPrimitive?.contentOrNull)
        assertEquals(serverNonce, resumeBodies[0]["unlock_proof"]?.jsonObject?.get("nonce")?.jsonPrimitive?.contentOrNull)
        assertEquals(
            "aura-operation-unlock-v1\u0000nodes.resume\u0000dev_mobile01\u0000$reqDigest\u0000$prevDigest\u0000$serverNonce",
            signedPayloads.last(),
        )
        assertFalse(controller.state.value.nodeTargets[0].panicHalted)

        controller.approveNodeWorkspace("dev_linuxbox1", "notes")
        runCurrent()
        assertTrue(calledPaths.contains("POST /v1/app/node/dev_linuxbox1/workspaces/notes/approve"))

        controller.disableNodeWorkspace("dev_linuxbox1", "aura")
        runCurrent()
        assertTrue(calledPaths.contains("POST /v1/app/node/dev_linuxbox1/workspaces/aura/disable"))

        controller.selectActiveProject(null)
        runCurrent()
        assertNull(controller.state.value.activeProjectId)
        assertFalse(
            resolveActiveProjectTargetState(
                controller.state.value.activeProjectId,
                controller.state.value.projects,
                controller.state.value.nodeTargets,
            ).sendBlocked,
        )
        assertTrue(patchedBodies.last().contains("\"project_id\":null"))

        controller.sendMessage("Back in General explicitly")
        runCurrent()
        val generalMsgJson = AuraWireJson.parseToJsonElement(sentMessageBodies.last()).jsonObject
        assertNull(generalMsgJson["project_id"])
        assertNull(generalMsgJson["execution_target"])
    }

    @Test
    fun apiClientRejectsPathTraversalAndQueryInjectionFailClosed() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        var networkCalled = false
        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler {
                    networkCalled = true
                    respondJson("{}")
                }
            },
        )
        val api = AuraApiClient(engine)
        val badSegments = listOf("", ".", "..", "../etc", "id/panic", "id\\x", "id?a=1", "id#frag", "id%2f1", "id with space")
        for (bad in badSegments) {
            var panicked = false
            try {
                api.panicNode("https://aura.example.com", "cred", bad)
            } catch (_: IllegalArgumentException) {
                panicked = true
            }
            assertTrue("panicNode must reject '$bad'", panicked)

            var wsRejected = false
            try {
                api.approveNodeWorkspace("https://aura.example.com", "cred", "dev_ok", bad)
            } catch (_: IllegalArgumentException) {
                wsRejected = true
            }
            assertTrue("approveNodeWorkspace must reject '$bad'", wsRejected)
        }
        val badSessions = listOf("", "main/../secret", "main/app/id?x=1", "main/app/id#h", "main/app/id%2f1", "main//app")
        for (bad in badSessions) {
            var rejected = false
            try {
                api.updateSessionProject("https://aura.example.com", "cred", bad, null)
            } catch (_: IllegalArgumentException) {
                rejected = true
            }
            assertTrue("updateSessionProject must reject '$bad'", rejected)
        }
        val dummyResume = NodeResumeRequest(
            requestDigest = "1".repeat(64),
            previewDigest = "2".repeat(64),
            unlockProof = UnlockProof("a".repeat(32), "ecdsa_p256_der", "BBBB"),
        )
        var resumeRejected = false
        try {
            api.resumeNode("https://aura.example.com", "cred", "../admin", dummyResume)
        } catch (_: IllegalArgumentException) {
            resumeRejected = true
        }
        assertTrue(resumeRejected)
        assertFalse(networkCalled)
    }

    @Test
    fun approvalCardsExtractTargetNodeWorkspaceContainmentAndMeshPairingMetadata() {
        val execCard = ApprovalCardView(
            tokenId = "tok_exec_1",
            kind = "turn",
            riskClass = "destructive",
            toolName = "exec",
            cardText = """
                Run command: rm -rf build/
                Target Node: MacBook Pro (dev_mac1234567, darwin)
                Workspace: aura (/Users/owner/aura)
                Containment: host_os_core
            """.trimIndent(),
        )
        val execMeta = parseApprovalTargetMetadata(execCard)
        assertTrue(execMeta.hasAny)
        assertEquals("MacBook Pro (dev_mac1234567, darwin)", execMeta.targetNode)
        assertEquals("aura (/Users/owner/aura)", execMeta.workspace)
        assertEquals("Host OS Containment", execMeta.containmentLabel)
        assertFalse(execMeta.isLinuxLandlock)

        val linuxCard = ApprovalCardView(
            tokenId = "tok_exec_2",
            kind = "turn",
            toolName = "write_file",
            targetDeviceId = "dev_linux01",
            targetDeviceName = "Linux Box",
            workspaceAlias = "aura",
            workspacePath = "/home/owner/aura",
            sandboxPosture = "linux_landlock",
        )
        val linuxMeta = parseApprovalTargetMetadata(linuxCard)
        assertEquals("Linux Box (dev_linux01)", linuxMeta.targetNode)
        assertEquals("aura (/home/owner/aura)", linuxMeta.workspace)
        assertEquals("Linux Landlock Sandbox", linuxMeta.containmentLabel)
        assertTrue(linuxMeta.isLinuxLandlock)

        val unifiedPairCard = ApprovalCardView(
            tokenId = "tok_pair_1",
            kind = "device_pair",
            riskClass = "trust_grant",
            unlockRequired = true,
            cardText = """
                Approve new device: Home Workstation (linux)
                Role: Standalone + E2EE Mesh Standby
                Mesh Node ID: mesh_node_home_01
                Mesh Key Fingerprint: ed25519:a1b2c3d4 / x25519:e5f60708
            """.trimIndent(),
        )
        val pairMeta = parseApprovalTargetMetadata(unifiedPairCard)
        assertTrue(pairMeta.hasAny)
        assertEquals("Standalone + E2EE Mesh Standby", pairMeta.pairingRole)
        assertEquals("mesh_node_home_01", pairMeta.meshNodeId)
        assertEquals("ed25519:a1b2c3d4 / x25519:e5f60708", pairMeta.meshFingerprint)
    }

    @Test
    fun unifiedDevicesAndNodesMergesTargetsWithPairedDevicesAndCountsActiveNodes() {
        val merged = mergeUnifiedDeviceNodes(
            nodeTargets = listOf(
                NodeTargetItem(
                    deviceId = "dev_1",
                    name = "MacBook Pro",
                    deviceRole = "executor",
                    osPlatform = "darwin",
                    online = true,
                    remoteExecEnabled = true,
                    approvedCapabilities = listOf("remote.workspace_read"),
                ),
            ),
            pairedDevices = listOf(
                PairedDeviceItem(
                    id = "dev_1",
                    name = "MacBook Pro",
                    platform = "darwin",
                    status = "active",
                    capabilities = listOf("nodes"),
                ),
                PairedDeviceItem(
                    id = "dev_phone",
                    name = "Pixel 9",
                    platform = "android",
                    status = "active",
                    capabilities = listOf("chat", "approvals"),
                ),
            ),
        )
        assertEquals(2, merged.size)
        assertEquals("Executor", merged[0].roleLabel)
        assertTrue(merged[0].online)
        assertTrue("nodes" in merged[0].capabilities)
        assertTrue("remote.workspace_read" in merged[0].capabilities)
        assertEquals("Companion", merged[1].roleLabel)

        val hubState = buildWorkspaceHubState(
            AuraUiState(
                nodeTargets = listOf(
                    NodeTargetItem(deviceId = "dev_1", name = "MacBook Pro", online = true, panicHalted = false),
                    NodeTargetItem(deviceId = "dev_2", name = "Linux Box", online = true, panicHalted = true),
                ),
            ),
        )
        assertEquals(2, hubState.onlineNodesCount)
        assertEquals(2, hubState.totalNodesCount)
        assertEquals(1, hubState.haltedNodesCount)
    }

    private fun createController(
        scope: CoroutineScope,
        dispatcher: kotlinx.coroutines.CoroutineDispatcher,
        onSign: (ByteArray) -> Unit = {},
        handler: suspend MockRequestHandleScope.(HttpRequestData) -> io.ktor.client.request.HttpResponseData,
    ): Triple<AuraAppController, AuraRealtimeClient, InMemoryStore> {
        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler { req -> handler(req) }
            },
        )
        val api = AuraApiClient(engine)
        val realtime = AuraRealtimeClient(api.httpClient, ioDispatcher = dispatcher)
        val local = InMemoryStore()
        val creds = InMemoryCredentials(
            PairedDeviceState(
                baseUrl = "https://aura.example.com",
                serverFingerprint = "sha256:0000",
                deviceId = "dev_mobile01",
                credential = "cred_secret",
                deviceName = "Pixel 9",
                publicKeyAlg = "ecdsa_p256",
            ),
        )
        val hw = FakeHardwareKeyStore(onSign)
        val controller = AuraAppController(
            scope = scope,
            api = api,
            realtime = realtime,
            localStore = local,
            credentialStore = creds,
            pairingCoordinator = PairingCoordinator(api, hw, creds),
            outboxCoordinator = OutboxCoordinator(api, local, creds, nowMs = { 1000L }),
            approvalCoordinator = ApprovalCoordinator(api, hw, creds, local),
            revocationCoordinator = RevocationCoordinator(realtime, local, creds, hw),
            nowMs = { 1000L },
        )
        return Triple(controller, realtime, local)
    }

    private fun MockRequestHandleScope.defaultMockResponse(req: HttpRequestData) = when {
        req.url.encodedPath == "/v1/app/sessions" -> respondJson("""{"sessions":[],"has_more":false}""")
        req.url.encodedPath == "/v1/app/approvals" -> respondJson("""{"approvals":[]}""")
        req.url.encodedPath == "/v1/app/clarifications" -> respondJson("""{"clarifications":[]}""")
        req.url.encodedPath == "/v1/app/personas" -> respondJson("""{"default_agent_id":"main","personas":[{"id":"main","name":"Aura","is_default":true}]}""")
        req.url.encodedPath == "/v1/app/canvas/panels" -> respondJson("""{"panels":[]}""")
        req.url.encodedPath == "/v1/app/activity/runs" -> respondJson("""{"runs":[],"pending_staff_clarifications":[]}""")
        req.url.encodedPath == "/v1/app/node/targets" -> respondJson("""{"targets":[]}""")
        req.url.encodedPath.endsWith("/events") -> respondJson("""{"session_id":"main/app/abc","events":[]}""")
        else -> respondJson("""{}""")
    }

    private fun MockRequestHandleScope.respondJson(
        body: String,
        status: HttpStatusCode = HttpStatusCode.OK,
    ) = respond(
        content = body,
        status = status,
        headers = headersOf(HttpHeaders.ContentType, ContentType.Application.Json.toString()),
    )

    private class FakeHardwareKeyStore(
        private val onSign: (ByteArray) -> Unit = {},
    ) : HardwareKeyStore {
        override suspend fun ensureUnlockKeyPair(): DevicePublicKey =
            DevicePublicKey("ecdsa_p256", "AAAA")

        override suspend fun signApprovalUnlock(
            canonicalMessage: ByteArray,
            promptTitle: String,
            promptSubtitle: String,
        ): UnlockSignature {
            onSign(canonicalMessage)
            return UnlockSignature("ecdsa_p256_der", "BBBB")
        }

        override suspend fun deleteUnlockKey() = Unit
    }

    private class InMemoryCredentials(private var state: PairedDeviceState?) : SecureCredentialStore {
        override suspend fun load(): PairedDeviceState? = state
        override suspend fun save(state: PairedDeviceState) { this.state = state }
        override suspend fun updateCursor(hubEpoch: String, lastWsSeq: Long) {
            state = state?.copy(hubEpoch = hubEpoch, lastWsSeq = lastWsSeq)
        }
        override suspend fun updatePreferences(
            appLockEnabled: Boolean?,
            palette: dev.aura.mobile.security.AuraPalette?,
            themeMode: dev.aura.mobile.security.AuraThemeMode?,
            quietHoursEnabled: Boolean?,
        ) {
            state = state?.copy(
                appLockEnabled = appLockEnabled ?: state!!.appLockEnabled,
                palette = palette ?: state!!.palette,
                themeMode = themeMode ?: state!!.themeMode,
                quietHoursEnabled = quietHoursEnabled ?: state!!.quietHoursEnabled,
            )
        }
        override suspend fun wipeAll() { state = null }
    }

    private class InMemoryStore : AuraLocalStore {
        private val sessions = linkedMapOf<String, SessionSummary>()
        private val events = linkedMapOf<String, List<TurnEvent>>()
        private val approvals = linkedMapOf<String, ApprovalCardView>()
        private val clarifications = linkedMapOf<String, ClarificationView>()
        private val outbox = linkedMapOf<String, OutboxMessage>()

        override suspend fun upsertSessions(sessions: List<SessionSummary>) {
            sessions.forEach { this.sessions[it.id] = it }
        }
        override suspend fun listSessions(): List<SessionSummary> = sessions.values.toList()
        override suspend fun upsertEvents(sessionId: String, events: List<TurnEvent>) { this.events[sessionId] = events }
        override suspend fun listEvents(sessionId: String): List<TurnEvent> = events[sessionId].orEmpty()
        override suspend fun latestEventSequence(sessionId: String): Long = events[sessionId]?.maxOfOrNull { it.sequence } ?: 0L
        override suspend fun replaceOpenApprovals(approvals: List<ApprovalCardView>) {
            this.approvals.clear()
            approvals.forEach { this.approvals[it.tokenId] = it }
        }
        override suspend fun upsertApproval(approval: ApprovalCardView) { approvals[approval.tokenId] = approval }
        override suspend fun listApprovals(): List<ApprovalCardView> = approvals.values.toList()
        override suspend fun replaceOpenClarifications(clarifications: List<ClarificationView>) {
            this.clarifications.clear()
            clarifications.forEach { this.clarifications[it.tokenId] = it }
        }
        override suspend fun upsertClarification(clarification: ClarificationView) { clarifications[clarification.tokenId] = clarification }
        override suspend fun listClarifications(): List<ClarificationView> = clarifications.values.toList()
        override suspend fun enqueueOutbox(message: OutboxMessage) { outbox[message.idempotencyKey] = message }
        override suspend fun listPendingOutbox(): List<OutboxMessage> =
            outbox.values.filter { it.state == OutboxState.QUEUED || it.state == OutboxState.SENDING }
        override suspend fun listOutboxForSession(sessionId: String): List<OutboxMessage> =
            outbox.values.filter { it.sessionId == sessionId && it.state != OutboxState.SENT }
        override suspend fun markOutboxState(idempotencyKey: String, state: OutboxState, attempts: Int, lastError: String?) {
            outbox[idempotencyKey]?.let {
                outbox[idempotencyKey] = it.copy(state = state, attempts = attempts, lastError = lastError)
            }
        }
        override suspend fun deleteOutbox(idempotencyKey: String) { outbox.remove(idempotencyKey) }
        override suspend fun wipeAll() {
            sessions.clear()
            events.clear()
            approvals.clear()
            clarifications.clear()
            outbox.clear()
        }
    }
}
