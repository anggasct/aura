package dev.aura.mobile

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
import dev.aura.mobile.protocol.ListProjectsResponse
import dev.aura.mobile.protocol.NodeTargetItem
import dev.aura.mobile.protocol.NodeWorkspaceSummary
import dev.aura.mobile.protocol.ProjectChangedPayload
import dev.aura.mobile.protocol.ProjectFolderSummary
import dev.aura.mobile.protocol.ProjectSummary
import dev.aura.mobile.protocol.SessionSummary
import dev.aura.mobile.protocol.SessionUpdatedPayload
import dev.aura.mobile.protocol.TurnEvent
import dev.aura.mobile.security.AuraPalette
import dev.aura.mobile.security.AuraThemeMode
import dev.aura.mobile.security.DevicePublicKey
import dev.aura.mobile.security.HardwareKeyStore
import dev.aura.mobile.security.PairedDeviceState
import dev.aura.mobile.security.SecureCredentialStore
import dev.aura.mobile.security.UnlockSignature
import dev.aura.mobile.storage.AuraLocalStore
import dev.aura.mobile.storage.OutboxMessage
import dev.aura.mobile.storage.OutboxState
import dev.aura.mobile.ui.components.buildActiveOverrideChips
import dev.aura.mobile.ui.components.hasActiveTurnOverrides
import dev.aura.mobile.ui.screens.DRAWER_HUB_LABEL
import dev.aura.mobile.ui.screens.HUB_SCREEN_TITLE
import dev.aura.mobile.ui.screens.OPERATIONS_MODULE_LABEL
import dev.aura.mobile.ui.screens.REMOTE_NODE_FOLDERS_LABEL
import dev.aura.mobile.ui.screens.WorkspaceHubState
import dev.aura.mobile.ui.screens.WorkspaceModuleId
import dev.aura.mobile.ui.screens.buildWorkspaceHubItems
import dev.aura.mobile.ui.state.AppRoute
import dev.aura.mobile.ui.state.AuraAppController
import dev.aura.mobile.ui.state.PROJECT_FILTER_ALL
import dev.aura.mobile.ui.state.PROJECT_FILTER_GENERAL
import dev.aura.mobile.ui.state.ProjectTargetStatus
import dev.aura.mobile.ui.state.SessionDrawerGroupingMode
import dev.aura.mobile.ui.state.SessionDrawerSortMode
import dev.aura.mobile.ui.state.SessionDrawerViewMode
import dev.aura.mobile.ui.state.SettingsDestinationId
import dev.aura.mobile.ui.state.applyProjectChanged
import dev.aura.mobile.ui.state.buildDrawerSessionSections
import dev.aura.mobile.ui.state.buildSettingsNavigationDestinations
import dev.aura.mobile.ui.state.defaultBackRouteFor
import dev.aura.mobile.ui.state.defaultDrawerGroupingMode
import dev.aura.mobile.ui.state.resolveActiveProjectTargetState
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
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.booleanOrNull
import kotlinx.serialization.json.contentOrNull
import kotlinx.serialization.json.jsonArray
import kotlinx.serialization.json.jsonObject
import kotlinx.serialization.json.jsonPrimitive
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertNotNull
import org.junit.Assert.assertNull
import org.junit.Assert.assertTrue
import org.junit.Test
import java.time.Instant

@OptIn(ExperimentalCoroutinesApi::class)
class MultiProjectWorkspacesMobileTest {

    @Test
    fun canonicalTerminologyRenamesHubOperationsFoldersAndPlacesProjectsInSettingsOnly() {
        assertEquals("Hub", DRAWER_HUB_LABEL)
        assertEquals("Hub", HUB_SCREEN_TITLE)
        assertEquals("Operations", OPERATIONS_MODULE_LABEL)
        assertEquals("Folders", REMOTE_NODE_FOLDERS_LABEL)

        val hubItems = buildWorkspaceHubItems(
            WorkspaceHubState(
                showLiveAgents = true,
                showLiveCanvas = true,
                showOperationsHub = true,
                showActiveNodes = true,
                showSmartHome = true,
                showHealthEvolution = true,
            ),
        )
        val opsItem = hubItems.first { it.id == WorkspaceModuleId.OPERATIONS_HUB }
        assertEquals("Operations", opsItem.title)
        assertFalse(hubItems.any { it.title.equals("Workspace", ignoreCase = true) })
        assertFalse(hubItems.any { it.title.equals("Projects", ignoreCase = true) })
        assertFalse(WorkspaceModuleId.entries.any { it.name.contains("PROJECT") })

        val settingsDestinations = buildSettingsNavigationDestinations()
        assertTrue(SettingsDestinationId.PROJECTS in settingsDestinations)
        assertEquals(AppRoute.SETTINGS, defaultBackRouteFor(AppRoute.PROJECTS))
    }

    @Test
    fun projectAndFolderWireModelsSerializeAndDeserializeCleanly() {
        val rawList = """
            {
              "projects": [
                {
                  "id": "proj_aura",
                  "slug": "aura",
                  "name": "Aura",
                  "instructions": "Use clean modular Go and Kotlin.",
                  "default_persona_id": "engineer",
                  "default_model_route": "deep",
                  "color": "cobalt",
                  "icon": "code",
                  "pinned": true,
                  "archived": false,
                  "host_kind": "station",
                  "online": true,
                  "manifest_drift": false,
                  "folders": [
                    {
                      "id": "fld_code",
                      "alias": "code",
                      "location": "station",
                      "root_path": "/srv/repos/aura",
                      "read_only": false,
                      "is_primary": true,
                      "sandbox_posture": "linux_landlock",
                      "online": true,
                      "sort_order": 0
                    },
                    {
                      "id": "fld_docs",
                      "alias": "docs",
                      "location": "station",
                      "root_path": "/srv/obsidian/aura",
                      "read_only": true,
                      "is_primary": false,
                      "sandbox_posture": "linux_landlock",
                      "online": true,
                      "sort_order": 1
                    }
                  ],
                  "session_count": 4,
                  "last_session_at": "2026-12-20T18:00:00Z"
                }
              ],
              "general_session_count": 3
            }
        """.trimIndent()

        val parsed = AuraWireJson.decodeFromString(ListProjectsResponse.serializer(), rawList)
        assertEquals(3, parsed.generalSessionCount)
        assertEquals(1, parsed.projects.size)
        val project = parsed.projects.single()
        assertEquals("proj_aura", project.id)
        assertEquals("Aura", project.name)
        assertEquals("engineer", project.defaultPersonaId)
        assertTrue(project.pinned)
        assertTrue(project.hasFolders)
        assertTrue(project.isStationHosted)
        assertEquals("Station · 2 folders", project.hostBadgeLabel)
        assertEquals("fld_code", project.primaryFolder?.id)
        assertTrue(project.folders[1].readOnly)

        val sessionRaw = """
            {
              "id": "engineer/app/s1",
              "agent_id": "engineer",
              "origin": "app",
              "title": "Landlock audit",
              "project_id": "proj_aura",
              "project_slug": "aura",
              "project_name": "Aura",
              "project_host_kind": "station",
              "project_folder_count": 2
            }
        """.trimIndent()
        val session = AuraWireJson.decodeFromString(SessionSummary.serializer(), sessionRaw)
        assertEquals("proj_aura", session.projectId)
        assertEquals("aura", session.projectSlug)
        assertEquals("Aura", session.projectName)
        assertEquals("station", session.projectHostKind)
        assertEquals(2, session.projectFolderCount)

        val wsRaw = """
            {
              "action": "deleted",
              "project_id": "proj_aura"
            }
        """.trimIndent()
        val wsPayload = AuraWireJson.decodeFromString(ProjectChangedPayload.serializer(), wsRaw)
        assertTrue(applyProjectChanged(parsed.projects, wsPayload).isEmpty())
    }

    @Test
    fun sessionGroupingSupportsAllAndByProjectWithPinnedFirstGeneralAndActiveNow() {
        val nowMillis = Instant.parse("2026-12-20T18:00:00Z").toEpochMilli()
        val finance = ProjectSummary(
            id = "proj_fin",
            slug = "finances",
            name = "Finances",
            pinned = false,
            updatedAt = "2026-12-20T10:00:00Z",
        )
        val aura = ProjectSummary(
            id = "proj_aura",
            slug = "aura",
            name = "Aura",
            pinned = true,
            hostKind = ProjectSummary.HOST_STATION,
            folders = listOf(
                ProjectFolderSummary(id = "f1", alias = "code", location = "station", rootPath = "/srv/aura", isPrimary = true),
            ),
            updatedAt = "2026-12-20T09:00:00Z",
        )
        val emptyProj = ProjectSummary(
            id = "proj_research",
            slug = "research",
            name = "Research",
            pinned = false,
            updatedAt = "2026-12-19T12:00:00Z",
        )
        val projects = listOf(finance, aura, emptyProj)

        assertEquals(SessionDrawerGroupingMode.BY_PROJECT, defaultDrawerGroupingMode(projects))
        assertEquals(SessionDrawerGroupingMode.ALL, defaultDrawerGroupingMode(emptyList()))

        val sessions = listOf(
            SessionSummary(id = "s_live", title = "Running build", projectId = "proj_aura", updatedAt = "2026-12-20T17:59:00Z"),
            SessionSummary(id = "s_aura_1", title = "Schema design", projectId = "proj_aura", updatedAt = "2026-12-20T15:00:00Z"),
            SessionSummary(id = "s_fin_1", title = "Tax prep", projectId = "proj_fin", updatedAt = "2026-12-20T16:00:00Z"),
            SessionSummary(id = "s_gen_1", title = "Quick question", projectId = null, updatedAt = "2026-12-20T17:00:00Z"),
        )

        val grouped = buildDrawerSessionSections(
            sessions = sessions,
            viewMode = SessionDrawerViewMode.ALL,
            sortMode = SessionDrawerSortMode.RECENT,
            nowEpochMillis = nowMillis,
            activeSessionId = "s_aura_1",
            runningTurnSessionIds = setOf("s_live"),
            pendingActionSessionIds = emptySet(),
            timezoneOffsetProvider = { 0L },
            groupingMode = SessionDrawerGroupingMode.BY_PROJECT,
            projects = projects,
            selectedProjectFilter = PROJECT_FILTER_ALL,
            includeEmptyProjects = true,
        )

        assertEquals(listOf("ACTIVE NOW", "Aura", "Finances", "Research", "General"), grouped.map { it.label })
        assertTrue(grouped[0].isLiveActive)
        assertEquals(listOf("s_live"), grouped[0].sessions.map { it.id })
        assertEquals("proj_aura", grouped[1].projectId)
        assertTrue(grouped[1].isCollapsible)
        assertEquals(listOf("s_aura_1"), grouped[1].sessions.map { it.id })
        assertEquals("proj_fin", grouped[2].projectId)
        assertEquals(listOf("s_fin_1"), grouped[2].sessions.map { it.id })
        assertEquals("proj_research", grouped[3].projectId)
        assertTrue(grouped[3].sessions.isEmpty())
        assertTrue(grouped[4].isGeneral)
        assertEquals(listOf("s_gen_1"), grouped[4].sessions.map { it.id })

        val filteredGeneral = buildDrawerSessionSections(
            sessions = sessions,
            nowEpochMillis = nowMillis,
            activeSessionId = "",
            runningTurnSessionIds = emptySet(),
            pendingActionSessionIds = emptySet(),
            timezoneOffsetProvider = { 0L },
            groupingMode = SessionDrawerGroupingMode.BY_PROJECT,
            projects = projects,
            selectedProjectFilter = PROJECT_FILTER_GENERAL,
        )
        assertEquals(1, filteredGeneral.size)
        assertEquals(listOf("s_gen_1"), filteredGeneral[0].sessions.map { it.id })

        val filteredAura = buildDrawerSessionSections(
            sessions = sessions,
            nowEpochMillis = nowMillis,
            activeSessionId = "",
            runningTurnSessionIds = emptySet(),
            pendingActionSessionIds = emptySet(),
            timezoneOffsetProvider = { 0L },
            groupingMode = SessionDrawerGroupingMode.ALL,
            projects = projects,
            selectedProjectFilter = "proj_aura",
        )
        assertEquals(listOf("s_live", "s_aura_1"), filteredAura.flatMap { it.sessions }.map { it.id })
    }

    @Test
    fun zeroFolderCreationNeedsZeroBiometricsWhileStationFolderRequiresHardwareProof() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val signedPayloads = mutableListOf<String>()
        val grantChallengeRequests = mutableListOf<JsonObject>()
        val createRequests = mutableListOf<JsonObject>()
        val reqDigest = "a".repeat(64)
        val prevDigest = "b".repeat(64)
        val serverNonce = "c".repeat(32)

        val (controller, realtime, _) = createController(
            scope = backgroundScope,
            dispatcher = dispatcher,
            onSign = { bytes -> signedPayloads.add(bytes.decodeToString()) },
        ) { req ->
            when {
                req.url.encodedPath == "/v1/app/projects/validate-path" -> respondJson(
                    """
                    {
                      "valid": true,
                      "canonical_path": "/srv/repos/aura",
                      "suggested_alias": "aura",
                      "suggested_name": "Aura",
                      "suggested_slug": "aura",
                      "is_git_repo": true,
                      "sandbox_posture": "linux_landlock"
                    }
                    """.trimIndent(),
                )
                req.method.value == "POST" && req.url.encodedPath == "/v1/app/projects/station-grant-challenge" -> {
                    grantChallengeRequests.add(AuraWireJson.parseToJsonElement((req.body as TextContent).text).jsonObject)
                    respondJson(
                        """
                        {
                          "request_digest": "$reqDigest",
                          "preview_digest": "$prevDigest",
                          "unlock_challenge": {
                            "nonce": "$serverNonce",
                            "operation_id": "projects.approve_station_folder",
                            "device_id": "dev_mobile01",
                            "request_digest": "$reqDigest",
                            "preview_digest": "$prevDigest",
                            "expires_at": "2026-12-20T20:00:00Z"
                          }
                        }
                        """.trimIndent(),
                    )
                }
                req.method.value == "POST" && req.url.encodedPath == "/v1/app/projects" -> {
                    val body = AuraWireJson.parseToJsonElement((req.body as TextContent).text).jsonObject
                    createRequests.add(body)
                    val name = body["name"]?.jsonPrimitive?.contentOrNull.orEmpty()
                    val hasFolders = body["folders"]?.jsonArray?.isNotEmpty() == true
                    val hostKind = if (hasFolders) "station" else "none"
                    val foldersJson = if (hasFolders) {
                        """[{"id":"fld_1","alias":"aura","location":"station","root_path":"/srv/repos/aura","read_only":false,"is_primary":true,"sandbox_posture":"linux_landlock"}]"""
                    } else {
                        "[]"
                    }
                    respondJson(
                        """{"project":{"id":"proj_${createRequests.size}","slug":"p${createRequests.size}","name":"$name","host_kind":"$hostKind","online":true,"folders":$foldersJson}}""",
                        HttpStatusCode.Created,
                    )
                }
                else -> defaultMockResponse(req)
            }
        }
        realtime.setStateForTest(RealtimeConnectionState.CONNECTED)
        controller.start()
        runCurrent()

        controller.openAddProjectSheet()
        controller.updateAddProjectSheet { it.copy(name = "Finances", instructions = "Track monthly budgets.") }
        assertFalse(controller.state.value.addProjectSheet.requiresBiometricOnSubmit)
        controller.submitAddProjectSheet()
        runCurrent()

        assertEquals(0, grantChallengeRequests.size)
        assertEquals(0, signedPayloads.size)
        assertEquals(1, createRequests.size)
        assertNull(createRequests[0]["unlock_proof"])
        assertEquals("Finances", controller.state.value.projects.first().name)
        assertFalse(controller.state.value.addProjectSheet.visible)

        controller.openAddProjectSheet()
        controller.updateAddProjectSheet { it.copy(stationPathInput = "/srv/repos/aura") }
        controller.validateDraftStationPath()
        runCurrent()
        assertTrue(controller.state.value.addProjectSheet.pathValidation?.valid == true)
        assertEquals("Aura", controller.state.value.addProjectSheet.name)

        controller.stageValidatedStationFolder()
        assertEquals(1, controller.state.value.addProjectSheet.draftFolders.size)
        assertTrue(controller.state.value.addProjectSheet.requiresBiometricOnSubmit)

        controller.stageRemoteNodeFolder("dev_mac1", "code", false, "host_os_core")
        assertNotNull(controller.state.value.addProjectSheet.error)
        assertEquals(1, controller.state.value.addProjectSheet.draftFolders.size)

        controller.submitAddProjectSheet()
        runCurrent()

        assertEquals(1, grantChallengeRequests.size)
        assertEquals("create_project", grantChallengeRequests.single()["action"]?.jsonPrimitive?.contentOrNull)
        val grantFolders = grantChallengeRequests.single()["folders"]!!.jsonArray
        assertEquals(1, grantFolders.size)
        assertEquals("/srv/repos/aura", grantFolders[0].jsonObject["root_path"]?.jsonPrimitive?.contentOrNull)
        assertEquals(false, grantFolders[0].jsonObject["read_only"]?.jsonPrimitive?.booleanOrNull)
        assertEquals(1, signedPayloads.size)
        assertEquals(
            "aura-operation-unlock-v1\u0000projects.approve_station_folder\u0000dev_mobile01\u0000$reqDigest\u0000$prevDigest\u0000$serverNonce",
            signedPayloads.single(),
        )
        assertEquals(reqDigest, createRequests[1]["request_digest"]?.jsonPrimitive?.contentOrNull)
        assertEquals(prevDigest, createRequests[1]["preview_digest"]?.jsonPrimitive?.contentOrNull)
        assertNotNull(createRequests[1]["unlock_proof"])
        assertEquals(2, controller.state.value.projects.size)
    }

    @Test
    fun controllerManagesSessionsMoveLiveSyncAndFolderReadOnlyBiometrics() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val signedPayloads = mutableListOf<String>()
        val patchedSessionBodies = mutableListOf<JsonObject>()
        val folderPatchBodies = mutableListOf<JsonObject>()
        val folderAddBodies = mutableListOf<JsonObject>()
        val grantChallengeBodies = mutableListOf<JsonObject>()
        var validatePathCalls = 0
        val serverReqDigest = "d".repeat(64)
        val serverPrevDigest = "e".repeat(64)
        val serverNonce = "f".repeat(32)

        val (controller, realtime, _) = createController(
            scope = backgroundScope,
            dispatcher = dispatcher,
            onSign = { bytes -> signedPayloads.add(bytes.decodeToString()) },
        ) { req ->
            when {
                req.url.encodedPath == "/v1/app/projects" && req.method.value == "GET" -> respondJson(
                    """
                    {
                      "projects": [
                        {
                          "id": "proj_aura",
                          "slug": "aura",
                          "name": "Aura",
                          "default_persona_id": "engineer",
                          "host_kind": "station",
                          "online": true,
                          "folders": [
                            {
                              "id": "fld_code",
                              "alias": "code",
                              "location": "station",
                              "root_path": "/srv/repos/aura",
                              "read_only": false,
                              "is_primary": true,
                              "sandbox_posture": "linux_landlock"
                            }
                          ]
                        }
                      ],
                      "general_session_count": 1
                    }
                    """.trimIndent(),
                )
                req.method.value == "POST" && req.url.encodedPath == "/v1/app/sessions" -> respondJson(
                    """{"session":{"id":"engineer/app/s_new","agent_id":"engineer","origin":"app","title":"","project_id":"proj_aura","project_name":"Aura"}}""",
                    HttpStatusCode.Created,
                )
                req.method.value == "PATCH" && req.url.encodedPath.startsWith("/v1/app/sessions/") -> {
                    val body = AuraWireJson.parseToJsonElement((req.body as TextContent).text).jsonObject
                    patchedSessionBodies.add(body)
                    respondJson("""{"session_id":"engineer/app/s_new","project_id":null,"updated":true}""")
                }
                req.url.encodedPath == "/v1/app/projects/validate-path" -> {
                    validatePathCalls++
                    val body = AuraWireJson.parseToJsonElement((req.body as TextContent).text).jsonObject
                    val path = body["root_path"]?.jsonPrimitive?.contentOrNull.orEmpty()
                    respondJson(
                        """{"valid":true,"canonical_path":"$path","suggested_alias":"docs","sandbox_posture":"linux_landlock"}""",
                    )
                }
                req.method.value == "POST" && req.url.encodedPath == "/v1/app/projects/station-grant-challenge" -> {
                    val body = AuraWireJson.parseToJsonElement((req.body as TextContent).text).jsonObject
                    grantChallengeBodies.add(body)
                    respondJson(
                        """
                        {
                          "request_digest": "$serverReqDigest",
                          "preview_digest": "$serverPrevDigest",
                          "unlock_challenge": {
                            "nonce": "$serverNonce",
                            "operation_id": "projects.approve_station_folder",
                            "device_id": "dev_mobile01",
                            "request_digest": "$serverReqDigest",
                            "preview_digest": "$serverPrevDigest",
                            "expires_at": "2026-12-20T20:00:00Z"
                          }
                        }
                        """.trimIndent(),
                    )
                }
                req.method.value == "POST" && req.url.encodedPath == "/v1/app/projects/proj_aura/folders" -> {
                    val body = AuraWireJson.parseToJsonElement((req.body as TextContent).text).jsonObject
                    folderAddBodies.add(body)
                    respondJson(
                        """
                        {
                          "project": {
                            "id": "proj_aura",
                            "slug": "aura",
                            "name": "Aura",
                            "host_kind": "station",
                            "online": true,
                            "folders": [
                              {"id":"fld_code","alias":"code","location":"station","root_path":"/srv/repos/aura","read_only":false,"is_primary":true},
                              {"id":"fld_docs","alias":"docs","location":"station","root_path":"/srv/obsidian/aura","read_only":true,"is_primary":false}
                            ]
                          }
                        }
                        """.trimIndent(),
                        HttpStatusCode.Created,
                    )
                }
                req.method.value == "PATCH" && req.url.encodedPath == "/v1/app/projects/proj_aura/folders/fld_code" -> {
                    val body = AuraWireJson.parseToJsonElement((req.body as TextContent).text).jsonObject
                    folderPatchBodies.add(body)
                    val ro = body["read_only"]?.jsonPrimitive?.booleanOrNull ?: false
                    val nextPath = body["root_path"]?.jsonPrimitive?.contentOrNull ?: "/srv/repos/aura"
                    respondJson(
                        """
                        {
                          "project": {
                            "id": "proj_aura",
                            "slug": "aura",
                            "name": "Aura",
                            "host_kind": "station",
                            "online": true,
                            "folders": [
                              {
                                "id": "fld_code",
                                "alias": "code",
                                "location": "station",
                                "root_path": "$nextPath",
                                "read_only": $ro,
                                "is_primary": true
                              }
                            ]
                          }
                        }
                        """.trimIndent(),
                    )
                }
                req.method.value == "DELETE" && req.url.encodedPath == "/v1/app/projects/proj_aura" -> respondJson(
                    """{"deleted":true,"detached_sessions":1}""",
                )
                else -> defaultMockResponse(req)
            }
        }
        realtime.setStateForTest(RealtimeConnectionState.CONNECTED)
        controller.start()
        runCurrent()

        controller.createSessionInProject("proj_aura")
        runCurrent()
        assertEquals("engineer/app/s_new", controller.state.value.activeSessionId)
        assertEquals("engineer", controller.state.value.activePersona)
        assertEquals("proj_aura", controller.state.value.activeProjectId)

        assertFalse(hasActiveTurnOverrides(null, null, null))
        assertTrue(buildActiveOverrideChips(null, null, null).isEmpty())

        val rwFolder = controller.state.value.projects.single().folders.single()
        controller.toggleProjectFolderReadOnly("proj_aura", rwFolder)
        runCurrent()
        assertEquals(0, signedPayloads.size)
        assertTrue(controller.state.value.projects.single().folders.single().readOnly)

        val roFolder = controller.state.value.projects.single().folders.single()
        controller.toggleProjectFolderReadOnly("proj_aura", roFolder)
        runCurrent()
        assertEquals(0, validatePathCalls)
        assertEquals(1, grantChallengeBodies.size)
        assertEquals("update_folder", grantChallengeBodies.last()["action"]?.jsonPrimitive?.contentOrNull)
        assertEquals("proj_aura", grantChallengeBodies.last()["project_id"]?.jsonPrimitive?.contentOrNull)
        assertEquals("fld_code", grantChallengeBodies.last()["folder_id"]?.jsonPrimitive?.contentOrNull)
        assertEquals(false, grantChallengeBodies.last()["folders"]!!.jsonArray[0].jsonObject["read_only"]?.jsonPrimitive?.booleanOrNull)
        assertEquals(1, signedPayloads.size)
        assertEquals(serverReqDigest, folderPatchBodies.last()["request_digest"]?.jsonPrimitive?.contentOrNull)
        assertEquals(serverPrevDigest, folderPatchBodies.last()["preview_digest"]?.jsonPrimitive?.contentOrNull)
        assertNotNull(folderPatchBodies.last()["unlock_proof"])
        assertFalse(controller.state.value.projects.single().folders.single().readOnly)

        val currentCodeFolder = controller.state.value.projects.single().folders.single()
        controller.updateStationFolderRootPath("proj_aura", currentCodeFolder, "/srv/repos/aura-v2")
        runCurrent()
        assertEquals(2, grantChallengeBodies.size)
        assertEquals("update_folder", grantChallengeBodies.last()["action"]?.jsonPrimitive?.contentOrNull)
        assertEquals("/srv/repos/aura-v2", grantChallengeBodies.last()["folders"]!!.jsonArray[0].jsonObject["root_path"]?.jsonPrimitive?.contentOrNull)
        assertEquals("/srv/repos/aura-v2", controller.state.value.projects.single().folders.single().rootPath)

        controller.openAddFolderForProject("proj_aura")
        controller.updateProjectsManagement { it.copy(folderPathInput = "/srv/obsidian/aura", folderReadOnly = true) }
        controller.validateProjectFolderPath("proj_aura")
        runCurrent()
        assertEquals(1, validatePathCalls)
        controller.addStationFolderToProject("proj_aura")
        runCurrent()
        assertEquals(3, grantChallengeBodies.size)
        assertEquals("add_folder", grantChallengeBodies.last()["action"]?.jsonPrimitive?.contentOrNull)
        assertEquals("proj_aura", grantChallengeBodies.last()["project_id"]?.jsonPrimitive?.contentOrNull)
        assertEquals("/srv/obsidian/aura", grantChallengeBodies.last()["folders"]!!.jsonArray[0].jsonObject["root_path"]?.jsonPrimitive?.contentOrNull)
        assertEquals(true, grantChallengeBodies.last()["folders"]!!.jsonArray[0].jsonObject["read_only"]?.jsonPrimitive?.booleanOrNull)
        assertEquals(serverReqDigest, folderAddBodies.single()["request_digest"]?.jsonPrimitive?.contentOrNull)
        assertEquals(serverPrevDigest, folderAddBodies.single()["preview_digest"]?.jsonPrimitive?.contentOrNull)
        assertNotNull(folderAddBodies.single()["unlock_proof"])

        controller.moveSessionToProject("engineer/app/s_new", null)
        runCurrent()
        assertEquals(JsonNull, patchedSessionBodies.last()["project_id"])
        assertNull(controller.state.value.activeProjectId)
        assertNull(controller.state.value.sessions.first { it.id == "engineer/app/s_new" }.projectId)

        controller.handleHubFrame(
            HubFrame(
                stream = "system",
                type = "project.changed",
                payload = AuraWireJson.encodeToJsonElement(
                    ProjectChangedPayload.serializer(),
                    ProjectChangedPayload(
                        action = "updated",
                        projectId = "proj_aura",
                        project = ProjectSummary(id = "proj_aura", slug = "aura", name = "Aura Renamed", pinned = true),
                    ),
                ),
            ),
        )
        runCurrent()
        assertEquals("Aura Renamed", controller.state.value.projects.single().name)

        controller.deleteProject("proj_aura")
        runCurrent()
        assertTrue(controller.state.value.projects.isEmpty())
    }

    @Test
    fun multiFolderStationProjectRequestsAuthoritativeBatchGrantChallenge() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val signedPayloads = mutableListOf<String>()
        val promptSubtitles = mutableListOf<String>()
        val grantChallengeRequests = mutableListOf<JsonObject>()
        val createRequests = mutableListOf<JsonObject>()
        val serverBatchReqDigest = "7".repeat(64)
        val serverBatchPrevDigest = "8".repeat(64)
        val batchNonce = "9".repeat(32)

        val (controller, realtime, _) = createController(
            scope = backgroundScope,
            dispatcher = dispatcher,
            onSign = { bytes -> signedPayloads.add(bytes.decodeToString()) },
            onSignSubtitle = { sub -> promptSubtitles.add(sub) },
        ) { req ->
            when {
                req.url.encodedPath == "/v1/app/projects/validate-path" -> {
                    val body = AuraWireJson.parseToJsonElement((req.body as TextContent).text).jsonObject
                    val path = body["root_path"]?.jsonPrimitive?.contentOrNull.orEmpty()
                    val alias = path.substringAfterLast('/')
                    respondJson(
                        """
                        {
                          "valid": true,
                          "canonical_path": "$path",
                          "suggested_alias": "$alias",
                          "suggested_name": "Aura Multi",
                          "sandbox_posture": "linux_landlock"
                        }
                        """.trimIndent(),
                    )
                }
                req.method.value == "POST" && req.url.encodedPath == "/v1/app/projects/station-grant-challenge" -> {
                    val body = AuraWireJson.parseToJsonElement((req.body as TextContent).text).jsonObject
                    grantChallengeRequests.add(body)
                    respondJson(
                        """
                        {
                          "request_digest": "$serverBatchReqDigest",
                          "preview_digest": "$serverBatchPrevDigest",
                          "unlock_challenge": {
                            "nonce": "$batchNonce",
                            "operation_id": "projects.approve_station_folder",
                            "device_id": "dev_mobile01",
                            "request_digest": "$serverBatchReqDigest",
                            "preview_digest": "$serverBatchPrevDigest",
                            "expires_at": "2026-12-20T20:00:00Z"
                          }
                        }
                        """.trimIndent(),
                    )
                }
                req.method.value == "POST" && req.url.encodedPath == "/v1/app/projects" -> {
                    createRequests.add(AuraWireJson.parseToJsonElement((req.body as TextContent).text).jsonObject)
                    respondJson(
                        """{"project":{"id":"proj_multi","slug":"aura-multi","name":"Aura Multi","host_kind":"station","online":true,"folders":[]}}""",
                        HttpStatusCode.Created,
                    )
                }
                else -> defaultMockResponse(req)
            }
        }
        realtime.setStateForTest(RealtimeConnectionState.CONNECTED)
        controller.start()
        runCurrent()

        controller.openAddProjectSheet()
        controller.updateAddProjectSheet { it.copy(stationPathInput = "/srv/repos/aura") }
        controller.validateDraftStationPath()
        runCurrent()
        controller.stageValidatedStationFolder()

        controller.updateAddProjectSheet { it.copy(stationPathInput = "/srv/obsidian/aura", stationReadOnly = true) }
        controller.validateDraftStationPath()
        runCurrent()
        controller.stageValidatedStationFolder()

        assertEquals(2, controller.state.value.addProjectSheet.draftFolders.size)
        controller.submitAddProjectSheet()
        runCurrent()

        assertEquals(1, grantChallengeRequests.size)
        assertEquals("create_project", grantChallengeRequests.single()["action"]?.jsonPrimitive?.contentOrNull)
        val foldersArr = grantChallengeRequests.single()["folders"]!!.jsonArray
        assertEquals(2, foldersArr.size)
        assertEquals("/srv/repos/aura", foldersArr[0].jsonObject["root_path"]?.jsonPrimitive?.contentOrNull)
        assertEquals(false, foldersArr[0].jsonObject["read_only"]?.jsonPrimitive?.booleanOrNull)
        assertEquals("/srv/obsidian/aura", foldersArr[1].jsonObject["root_path"]?.jsonPrimitive?.contentOrNull)
        assertEquals(true, foldersArr[1].jsonObject["read_only"]?.jsonPrimitive?.booleanOrNull)
        assertEquals(1, signedPayloads.size)
        assertEquals(
            "aura-operation-unlock-v1\u0000projects.approve_station_folder\u0000dev_mobile01\u0000$serverBatchReqDigest\u0000$serverBatchPrevDigest\u0000$batchNonce",
            signedPayloads.single(),
        )
        assertTrue(promptSubtitles.single().contains("2 Station folders"))
        assertTrue(promptSubtitles.single().contains("/srv/repos/aura"))
        assertTrue(promptSubtitles.single().contains("/srv/obsidian/aura"))
        assertEquals(serverBatchReqDigest, createRequests.single()["request_digest"]?.jsonPrimitive?.contentOrNull)
        assertEquals(serverBatchPrevDigest, createRequests.single()["preview_digest"]?.jsonPrimitive?.contentOrNull)
        assertEquals(batchNonce, createRequests.single()["unlock_proof"]?.jsonObject?.get("nonce")?.jsonPrimitive?.contentOrNull)
    }

    @Test
    fun selectActiveProjectRollsBackOnErrorAndProjectChangedRefreshesSessionMetadata() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val (controller, realtime, _) = createController(
            scope = backgroundScope,
            dispatcher = dispatcher,
        ) { req ->
            when {
                req.url.encodedPath == "/v1/app/sessions" -> respondJson(
                    """
                    {
                      "sessions": [
                        {
                          "id": "main/app/s1",
                          "agent_id": "main",
                          "origin": "app",
                          "title": "Active Chat",
                          "project_id": "proj_a",
                          "project_slug": "alpha",
                          "project_name": "Alpha",
                          "project_host_kind": "station",
                          "project_folder_count": 1
                        }
                      ],
                      "has_more": false
                    }
                    """.trimIndent(),
                )
                req.url.encodedPath == "/v1/app/projects" -> respondJson(
                    """
                    {
                      "projects": [
                        {
                          "id": "proj_a",
                          "slug": "alpha",
                          "name": "Alpha",
                          "host_kind": "station",
                          "online": true,
                          "folders": [
                            {"id":"f1","alias":"a","location":"station","root_path":"/srv/a","is_primary":true}
                          ]
                        },
                        {
                          "id": "proj_archived",
                          "slug": "archived",
                          "name": "Archived",
                          "archived": true,
                          "host_kind": "none",
                          "online": true,
                          "folders": []
                        }
                      ],
                      "general_session_count": 0
                    }
                    """.trimIndent(),
                )
                req.method.value == "PATCH" && req.url.encodedPath.startsWith("/v1/app/sessions/") -> respondJson(
                    """{"error":{"code":"project_archived","message":"Project is archived"}}""",
                    HttpStatusCode.Conflict,
                )
                else -> defaultMockResponse(req)
            }
        }
        realtime.setStateForTest(RealtimeConnectionState.CONNECTED)
        controller.start()
        runCurrent()

        controller.openSession(controller.state.value.sessions.single())
        runCurrent()
        assertEquals("proj_a", controller.state.value.activeProjectId)

        controller.selectActiveProject("proj_archived")
        runCurrent()
        assertEquals("proj_a", controller.state.value.activeProjectId)
        val rolledBack = controller.state.value.sessions.single { it.id == "main/app/s1" }
        assertEquals("proj_a", rolledBack.projectId)
        assertEquals("Alpha", rolledBack.projectName)
        assertEquals(1, rolledBack.projectFolderCount)
        assertTrue(controller.state.value.toastIsError)

        controller.handleHubFrame(
            HubFrame(
                stream = "system",
                type = "project.changed",
                payload = AuraWireJson.encodeToJsonElement(
                    ProjectChangedPayload.serializer(),
                    ProjectChangedPayload(
                        action = "folders_changed",
                        projectId = "proj_a",
                        project = ProjectSummary(
                            id = "proj_a",
                            slug = "alpha-v2",
                            name = "Alpha V2",
                            hostKind = ProjectSummary.HOST_STATION,
                            folders = listOf(
                                ProjectFolderSummary(id = "f1", alias = "a", location = "station", rootPath = "/srv/a", isPrimary = true),
                                ProjectFolderSummary(id = "f2", alias = "b", location = "station", rootPath = "/srv/b", readOnly = true),
                            ),
                        ),
                    ),
                ),
            ),
        )
        runCurrent()

        val refreshedSession = controller.state.value.sessions.single { it.id == "main/app/s1" }
        assertEquals("alpha-v2", refreshedSession.projectSlug)
        assertEquals("Alpha V2", refreshedSession.projectName)
        assertEquals("station", refreshedSession.projectHostKind)
        assertEquals(2, refreshedSession.projectFolderCount)
    }

    @Test
    fun archivedAndZeroFolderProjectTargetStatesFollowFailClosedMatrix() {
        val zeroFolder = ProjectSummary(id = "proj_life", slug = "life", name = "Life", hostKind = ProjectSummary.HOST_NONE)
        val archived = ProjectSummary(id = "proj_old", slug = "old", name = "Old", archived = true)
        val stationTwo = ProjectSummary(
            id = "proj_code",
            slug = "code",
            name = "Aura",
            hostKind = ProjectSummary.HOST_STATION,
            folders = listOf(
                ProjectFolderSummary(id = "f1", alias = "code", location = "station", rootPath = "/srv/a", isPrimary = true),
                ProjectFolderSummary(id = "f2", alias = "docs", location = "station", rootPath = "/srv/b", readOnly = true),
            ),
        )
        val all = listOf(zeroFolder, archived, stationTwo)

        val zeroRes = resolveActiveProjectTargetState("proj_life", all, emptyList())
        assertEquals(ProjectTargetStatus.NO_FOLDERS, zeroRes.status)
        assertNull(zeroRes.pillBadge)
        assertFalse(zeroRes.sendBlocked)

        val archRes = resolveActiveProjectTargetState("proj_old", all, emptyList())
        assertEquals(ProjectTargetStatus.ARCHIVED, archRes.status)
        assertTrue(archRes.sendBlocked)
        assertEquals("Archived", archRes.pillBadge)

        val stRes = resolveActiveProjectTargetState("proj_code", all, emptyList())
        assertEquals(ProjectTargetStatus.STATION_READY, stRes.status)
        assertEquals("2 folders", stRes.pillBadge)
        assertFalse(stRes.sendBlocked)
    }

    @Test
    fun projectApiMethodsRejectUnsafePathSegmentsFailClosed() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        var called = false
        val engine = MockEngine(
            MockEngineConfig().apply {
                this.dispatcher = dispatcher
                addHandler {
                    called = true
                    respondJson("{}")
                }
            },
        )
        val api = AuraApiClient(engine)
        val badIds = listOf("", ".", "..", "../etc", "p/1", "p?x=1", "p#frag")
        for (bad in badIds) {
            var deleteRejected = false
            try {
                api.deleteProject("https://aura.example.com", "cred", bad)
            } catch (_: IllegalArgumentException) {
                deleteRejected = true
            }
            assertTrue("deleteProject must reject '$bad'", deleteRejected)

            var folderRejected = false
            try {
                api.deleteProjectFolder("https://aura.example.com", "cred", "proj_ok", bad)
            } catch (_: IllegalArgumentException) {
                folderRejected = true
            }
            assertTrue("deleteProjectFolder must reject '$bad'", folderRejected)
        }
        assertFalse(called)
    }

    @Test
    fun unsentNewChatRefreshesMaterializedSessionAndKeepsSelectedProjectBound() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val serverSessions = mutableListOf<String>()
        val sentProjectIds = mutableListOf<String?>()

        val (controller, realtime, _) = createController(
            scope = backgroundScope,
            dispatcher = dispatcher,
        ) { req ->
            when {
                req.url.encodedPath == "/v1/app/projects" && req.method.value == "GET" -> respondJson(
                    """
                    {
                      "projects": [
                        {
                          "id": "proj_aura",
                          "slug": "aura",
                          "name": "Aura",
                          "host_kind": "station",
                          "online": true,
                          "folders": [
                            {"id": "fld_1", "alias": "code", "location": "station", "root_path": "/srv/repos/aura", "read_only": false, "is_primary": true}
                          ]
                        }
                      ]
                    }
                    """.trimIndent(),
                )
                req.url.encodedPath == "/v1/app/sessions" && req.method.value == "GET" -> {
                    val items = serverSessions.joinToString(",") { sid ->
                        """{"id":"$sid","agent_id":"main","project_id":"proj_aura","project_slug":"aura","project_name":"Aura","project_host_kind":"station","project_folder_count":1,"updated_at":"2026-12-21T10:00:00Z"}"""
                    }
                    respondJson("""{"sessions":[$items],"has_more":false}""")
                }
                req.method.value == "POST" && req.url.encodedPath.startsWith("/v1/app/sessions/") && req.url.encodedPath.endsWith("/messages") -> {
                    val body = AuraWireJson.parseToJsonElement((req.body as TextContent).text).jsonObject
                    val rawSid = req.url.encodedPath.removePrefix("/v1/app/sessions/").removeSuffix("/messages")
                    val sid = rawSid.replace("%2F", "/").replace("%2f", "/")
                    val pid = body["project_id"]?.jsonPrimitive?.contentOrNull
                    sentProjectIds.add(pid)
                    if (sid !in serverSessions) {
                        serverSessions.add(sid)
                    }
                    respondJson("""{"kind":"turn","turn_id":"turn_${sentProjectIds.size}","session_id":"$sid","state":"accepted"}""")
                }
                req.url.encodedPath.endsWith("/events") -> respondJson("""{"events":[],"has_more":false}""")
                else -> defaultMockResponse(req)
            }
        }
        realtime.setStateForTest(RealtimeConnectionState.CONNECTED)
        controller.start()
        runCurrent()

        controller.newSession()
        runCurrent()
        val unsentSessionId = controller.state.value.activeSessionId
        assertTrue(unsentSessionId.isNotBlank())
        assertFalse(controller.state.value.sessions.any { it.id == unsentSessionId })

        controller.selectActiveProject("proj_aura")
        runCurrent()
        assertEquals("proj_aura", controller.state.value.activeProjectId)

        controller.sendMessage("Turn 1 in selected project")
        runCurrent()

        assertEquals(listOf<String?>("proj_aura"), sentProjectIds)
        assertEquals("proj_aura", controller.state.value.activeProjectId)
        val materialized = controller.state.value.sessions.firstOrNull { it.id == unsentSessionId }
        assertNotNull("newly materialized session should be refreshed into sessions list", materialized)
        assertEquals("proj_aura", materialized!!.projectId)

        controller.sendMessage("Turn 2 keeps project")
        runCurrent()
        assertEquals(listOf<String?>("proj_aura", "proj_aura"), sentProjectIds)
    }

    @Test
    fun sessionUpdatedPreservesProjectNameAndTriggersBackgroundProjectRefresh() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        var projectFetchCount = 0
        var serveProjects = false

        val (controller, realtime, _) = createController(
            scope = backgroundScope,
            dispatcher = dispatcher,
        ) { req ->
            when {
                req.url.encodedPath == "/v1/app/sessions" -> respondJson(
                    """
                    {
                      "sessions": [
                        {
                          "id": "main/app/s1",
                          "agent_id": "main",
                          "origin": "app",
                          "title": "Aura Chat",
                          "project_id": "proj_123",
                          "project_slug": "aura",
                          "project_name": "Aura",
                          "project_host_kind": "station",
                          "project_folder_count": 2
                        }
                      ],
                      "has_more": false
                    }
                    """.trimIndent(),
                )
                req.url.encodedPath == "/v1/app/projects" -> {
                    projectFetchCount++
                    if (!serveProjects) {
                        respondJson("""{"projects":[],"general_session_count":0}""")
                    } else {
                        respondJson(
                            """
                            {
                              "projects": [
                                {
                                  "id": "proj_123",
                                  "slug": "aura",
                                  "name": "Aura",
                                  "color": "cobalt",
                                  "icon": "code",
                                  "host_kind": "station",
                                  "online": true,
                                  "folders": [
                                    {"id":"f1","alias":"code","location":"station","root_path":"/srv/aura","is_primary":true}
                                  ]
                                },
                                {
                                  "id": "proj_beta",
                                  "slug": "beta",
                                  "name": "Beta",
                                  "host_kind": "station",
                                  "online": true,
                                  "folders": [
                                    {"id":"f2","alias":"app","location":"station","root_path":"/srv/beta","is_primary":true}
                                  ]
                                }
                              ],
                              "general_session_count": 0
                            }
                            """.trimIndent(),
                        )
                    }
                }
                else -> defaultMockResponse(req)
            }
        }
        realtime.setStateForTest(RealtimeConnectionState.CONNECTED)
        controller.start()
        runCurrent()

        assertTrue(controller.state.value.projects.isEmpty())
        val initialFetches = projectFetchCount
        serveProjects = true

        controller.handleHubFrame(
            HubFrame(
                stream = "chat",
                type = "session.updated",
                sessionId = "main/app/s1",
                payload = AuraWireJson.parseToJsonElement(
                    """{"session_id":"main/app/s1","project_id":"proj_123"}""",
                ),
            ),
        )
        runCurrent()

        val afterMinimalUpdate = controller.state.value.sessions.single { it.id == "main/app/s1" }
        assertEquals("proj_123", afterMinimalUpdate.projectId)
        assertEquals("Aura", afterMinimalUpdate.projectName)
        assertEquals("aura", afterMinimalUpdate.projectSlug)
        assertEquals("station", afterMinimalUpdate.projectHostKind)
        assertEquals(2, afterMinimalUpdate.projectFolderCount)
        assertTrue("unknown project_id must trigger background GET /v1/app/projects", projectFetchCount > initialFetches)
        assertEquals(2, controller.state.value.projects.size)

        val fetchesBeforeEnriched = projectFetchCount
        controller.handleHubFrame(
            HubFrame(
                stream = "chat",
                type = "session.updated",
                sessionId = "main/app/s1",
                payload = AuraWireJson.encodeToJsonElement(
                    SessionUpdatedPayload.serializer(),
                    SessionUpdatedPayload(
                        sessionId = "main/app/s1",
                        projectId = "proj_gamma",
                        projectSlug = "gamma",
                        projectName = "Gamma",
                        projectHostKind = "station",
                        projectFolderCount = 3,
                    ),
                ),
            ),
        )
        runCurrent()

        val afterEnriched = controller.state.value.sessions.single { it.id == "main/app/s1" }
        assertEquals("proj_gamma", afterEnriched.projectId)
        assertEquals("Gamma", afterEnriched.projectName)
        assertEquals("gamma", afterEnriched.projectSlug)
        assertEquals("station", afterEnriched.projectHostKind)
        assertEquals(3, afterEnriched.projectFolderCount)
        assertTrue(projectFetchCount > fetchesBeforeEnriched)

        controller.handleHubFrame(
            HubFrame(
                stream = "chat",
                type = "session.updated",
                sessionId = "main/app/s1",
                payload = AuraWireJson.parseToJsonElement(
                    """{"session_id":"main/app/s1","project_id":null}""",
                ),
            ),
        )
        runCurrent()

        val afterReset = controller.state.value.sessions.single { it.id == "main/app/s1" }
        assertNull(afterReset.projectId)
        assertNull(afterReset.projectName)
        assertNull(afterReset.projectSlug)
        assertNull(afterReset.projectHostKind)
        assertEquals(0, afterReset.projectFolderCount)
        assertNull(controller.state.value.activeProjectId)
    }

    @Test
    fun coldStartRestoresCachedProjectsAndResilientRefreshSurvivesSiblingFailures() = runTest(UnconfinedTestDispatcher()) {
        val dispatcher = UnconfinedTestDispatcher(testScheduler)
        val sharedStore = InMemoryStore()

        val (firstController, firstRealtime, _) = createController(
            scope = backgroundScope,
            dispatcher = dispatcher,
            localStore = sharedStore,
        ) { req ->
            when {
                req.url.encodedPath == "/v1/app/sessions" -> respondJson(
                    """
                    {
                      "sessions": [
                        {
                          "id": "main/app/s1",
                          "agent_id": "main",
                          "origin": "app",
                          "title": "Cached Chat",
                          "project_id": "proj_aura",
                          "project_slug": "aura",
                          "project_name": "Aura",
                          "project_host_kind": "station",
                          "project_folder_count": 1
                        }
                      ],
                      "has_more": false
                    }
                    """.trimIndent(),
                )
                req.url.encodedPath == "/v1/app/projects" -> respondJson(
                    """
                    {
                      "projects": [
                        {
                          "id": "proj_aura",
                          "slug": "aura",
                          "name": "Aura",
                          "host_kind": "station",
                          "online": true,
                          "folders": [
                            {"id":"f1","alias":"code","location":"station","root_path":"/srv/aura","is_primary":true}
                          ]
                        }
                      ],
                      "general_session_count": 4
                    }
                    """.trimIndent(),
                )
                else -> defaultMockResponse(req)
            }
        }
        firstRealtime.setStateForTest(RealtimeConnectionState.CONNECTED)
        firstController.start()
        runCurrent()

        val persisted = requireNotNull(sharedStore.loadProjectsSnapshot())
        assertEquals(listOf("proj_aura"), persisted.projects.map { it.id })
        assertEquals(4, persisted.generalSessionCount)

        val (coldController, coldRealtime, _) = createController(
            scope = backgroundScope,
            dispatcher = dispatcher,
            localStore = sharedStore,
        ) { req ->
            when (req.url.encodedPath) {
                "/v1/app/projects", "/v1/app/sessions", "/v1/app/approvals", "/v1/app/clarifications" -> respondJson(
                    """{"error":{"code":"unavailable","message":"offline"}}""",
                    HttpStatusCode.ServiceUnavailable,
                )
                else -> defaultMockResponse(req)
            }
        }
        coldRealtime.setStateForTest(RealtimeConnectionState.DISCONNECTED)
        coldController.start()
        runCurrent()

        assertEquals(listOf("Aura"), coldController.state.value.projects.map { it.name })
        assertEquals(4, coldController.state.value.generalSessionCount)
        assertEquals("proj_aura", coldController.state.value.activeProjectId)

        val resilientStore = InMemoryStore()
        resilientStore.upsertSessions(
            listOf(
                SessionSummary(
                    id = "main/app/s_sync",
                    agentId = "main",
                    origin = "app",
                    title = "Initial General",
                    projectId = null,
                ),
            ),
        )
        val (resilientController, resilientRealtime, _) = createController(
            scope = backgroundScope,
            dispatcher = dispatcher,
            localStore = resilientStore,
        ) { req ->
            when (req.url.encodedPath) {
                "/v1/app/approvals" -> respondJson(
                    """{"error":{"code":"internal","message":"approvals down"}}""",
                    HttpStatusCode.InternalServerError,
                )
                "/v1/app/clarifications" -> respondJson(
                    """{"error":{"code":"internal","message":"clarifications down"}}""",
                    HttpStatusCode.InternalServerError,
                )
                "/v1/app/sessions" -> respondJson(
                    """
                    {
                      "sessions": [
                        {
                          "id": "main/app/s_sync",
                          "agent_id": "main",
                          "origin": "app",
                          "title": "Moved on Web",
                          "project_id": "proj_aura",
                          "project_slug": "aura",
                          "project_name": "Aura",
                          "project_host_kind": "station",
                          "project_folder_count": 1
                        }
                      ],
                      "has_more": false
                    }
                    """.trimIndent(),
                )
                "/v1/app/projects" -> respondJson(
                    """
                    {
                      "projects": [
                        {
                          "id": "proj_aura",
                          "slug": "aura",
                          "name": "Aura",
                          "host_kind": "station",
                          "online": true,
                          "folders": []
                        }
                      ],
                      "general_session_count": 2
                    }
                    """.trimIndent(),
                )
                else -> defaultMockResponse(req)
            }
        }
        resilientRealtime.setStateForTest(RealtimeConnectionState.CONNECTED)
        resilientController.start()
        runCurrent()

        assertEquals(listOf("Aura"), resilientController.state.value.projects.map { it.name })
        assertEquals(2, resilientController.state.value.generalSessionCount)
        assertEquals("proj_aura", resilientController.state.value.activeProjectId)
        assertNull(resilientController.state.value.projectsManagement.error)

        val (failingProjectsController, failingRealtime, _) = createController(
            scope = backgroundScope,
            dispatcher = dispatcher,
        ) { req ->
            when (req.url.encodedPath) {
                "/v1/app/projects" -> respondJson(
                    """{"error":{"code":"internal","message":"projects db offline"}}""",
                    HttpStatusCode.InternalServerError,
                )
                else -> defaultMockResponse(req)
            }
        }
        failingRealtime.setStateForTest(RealtimeConnectionState.CONNECTED)
        failingProjectsController.start()
        runCurrent()

        assertTrue(failingProjectsController.state.value.projects.isEmpty())
        assertNotNull(failingProjectsController.state.value.projectsManagement.error)
    }

    @Test
    fun drawerGroupingAndTopbarTargetNeverLeakRawProjectIds() {
        val nowMillis = Instant.parse("2026-12-23T10:00:00Z").toEpochMilli()
        val orphanSessions = listOf(
            SessionSummary(
                id = "s_named",
                title = "Named Orphan",
                projectId = "proj_named_111",
                projectName = "Aura",
                projectSlug = "aura",
                updatedAt = "2026-12-23T09:50:00Z",
            ),
            SessionSummary(
                id = "s_slug",
                title = "Slug Orphan",
                projectId = "proj_slug_222",
                projectName = null,
                projectSlug = "finances",
                updatedAt = "2026-12-23T09:40:00Z",
            ),
            SessionSummary(
                id = "s_raw",
                title = "Metadata-less Orphan",
                projectId = "proj_raw_999999",
                projectName = null,
                projectSlug = null,
                updatedAt = "2026-12-23T09:30:00Z",
            ),
        )

        val orphanSections = buildDrawerSessionSections(
            sessions = orphanSessions,
            nowEpochMillis = nowMillis,
            activeSessionId = "",
            runningTurnSessionIds = emptySet(),
            pendingActionSessionIds = emptySet(),
            timezoneOffsetProvider = { 0L },
            groupingMode = SessionDrawerGroupingMode.BY_PROJECT,
            projects = emptyList(),
            selectedProjectFilter = PROJECT_FILTER_ALL,
        )
        val labelsByProjectId = orphanSections.associate { it.projectId to it.label }
        assertEquals("Aura", labelsByProjectId["proj_named_111"])
        assertEquals("finances", labelsByProjectId["proj_slug_222"])
        assertEquals("Project", labelsByProjectId["proj_raw_999999"])
        assertTrue(orphanSections.none { it.label.startsWith("proj_") })

        val blankKnownProject = ProjectSummary(id = "proj_blank_777", slug = "", name = "")
        val knownSections = buildDrawerSessionSections(
            sessions = listOf(
                SessionSummary(id = "s_known", title = "Blank metadata", projectId = "proj_blank_777", updatedAt = "2026-12-23T09:00:00Z"),
            ),
            nowEpochMillis = nowMillis,
            activeSessionId = "",
            runningTurnSessionIds = emptySet(),
            pendingActionSessionIds = emptySet(),
            timezoneOffsetProvider = { 0L },
            groupingMode = SessionDrawerGroupingMode.BY_PROJECT,
            projects = listOf(blankKnownProject),
            selectedProjectFilter = PROJECT_FILTER_ALL,
        )
        assertEquals("Project", knownSections.single { it.projectId == "proj_blank_777" }.label)

        val topbarWithNameFallback = resolveActiveProjectTargetState(
            activeProjectId = "proj_aura_123",
            projects = emptyList(),
            nodeTargets = emptyList(),
            fallbackProjectName = "Aura",
            fallbackProjectSlug = "aura",
        )
        assertEquals("Aura", topbarWithNameFallback.pillLabel)
        assertFalse(topbarWithNameFallback.isGeneral)
        assertEquals(ProjectTargetStatus.NO_FOLDERS, topbarWithNameFallback.status)

        val topbarWithSlugFallback = resolveActiveProjectTargetState(
            activeProjectId = "proj_aura_123",
            projects = emptyList(),
            nodeTargets = emptyList(),
            fallbackProjectName = null,
            fallbackProjectSlug = "aura",
        )
        assertEquals("aura", topbarWithSlugFallback.pillLabel)
        assertFalse(topbarWithSlugFallback.isGeneral)

        val topbarWithGenericFallback = resolveActiveProjectTargetState(
            activeProjectId = "proj_raw_999999",
            projects = emptyList(),
            nodeTargets = emptyList(),
            fallbackProjectName = null,
            fallbackProjectSlug = null,
        )
        assertEquals("Project", topbarWithGenericFallback.pillLabel)
        assertFalse(topbarWithGenericFallback.pillLabel.startsWith("proj_"))
        assertFalse(topbarWithGenericFallback.isGeneral)

        val topbarGeneral = resolveActiveProjectTargetState(
            activeProjectId = null,
            projects = emptyList(),
            nodeTargets = emptyList(),
            fallbackProjectName = "Aura",
        )
        assertEquals("General", topbarGeneral.pillLabel)
        assertTrue(topbarGeneral.isGeneral)

        val topbarKnownBlank = resolveActiveProjectTargetState(
            activeProjectId = "proj_blank_777",
            projects = listOf(blankKnownProject),
            nodeTargets = emptyList(),
        )
        assertEquals("Project", topbarKnownBlank.pillLabel)
        assertFalse(topbarKnownBlank.pillLabel.startsWith("proj_"))
    }

    private fun createController(
        scope: CoroutineScope,
        dispatcher: kotlinx.coroutines.CoroutineDispatcher,
        localStore: InMemoryStore = InMemoryStore(),
        onSign: (ByteArray) -> Unit = {},
        onSignSubtitle: (String) -> Unit = {},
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
        val local = localStore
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
        val hw = FakeHardwareKeyStore(onSign, onSignSubtitle)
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
        req.url.encodedPath == "/v1/app/projects" -> respondJson("""{"projects":[],"general_session_count":0}""")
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
        private val onSignSubtitle: (String) -> Unit = {},
    ) : HardwareKeyStore {
        override suspend fun ensureUnlockKeyPair(): DevicePublicKey = DevicePublicKey("ecdsa_p256", "AAAA")

        override suspend fun signApprovalUnlock(
            canonicalMessage: ByteArray,
            promptTitle: String,
            promptSubtitle: String,
        ): UnlockSignature {
            onSign(canonicalMessage)
            onSignSubtitle(promptSubtitle)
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
            palette: AuraPalette?,
            themeMode: AuraThemeMode?,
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
        private var projectsSnapshot: ListProjectsResponse? = null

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
        override suspend fun saveProjectsSnapshot(snapshot: ListProjectsResponse, updatedAtMs: Long) {
            projectsSnapshot = snapshot
        }
        override suspend fun loadProjectsSnapshot(): ListProjectsResponse? = projectsSnapshot
        override suspend fun deleteOutbox(idempotencyKey: String) { outbox.remove(idempotencyKey) }
        override suspend fun wipeAll() {
            sessions.clear()
            events.clear()
            approvals.clear()
            clarifications.clear()
            outbox.clear()
            projectsSnapshot = null
        }
    }
}
