package dev.aura.mobile.network

import dev.aura.mobile.crypto.CanonicalBaseUrl
import dev.aura.mobile.crypto.HexCodec
import dev.aura.mobile.crypto.PlatformCrypto
import dev.aura.mobile.protocol.ActivityRunsResponse
import dev.aura.mobile.protocol.ActivityTraceResponse
import dev.aura.mobile.protocol.AnswerClarificationRequest
import dev.aura.mobile.protocol.AnswerClarificationResponse
import dev.aura.mobile.protocol.ApiErrorEnvelope
import dev.aura.mobile.protocol.AppApiException
import dev.aura.mobile.protocol.ApprovalCardView
import dev.aura.mobile.protocol.ApprovalChallengeRequest
import dev.aura.mobile.protocol.ApprovalChallengeResponse
import dev.aura.mobile.protocol.AttachmentUploadResponse
import dev.aura.mobile.protocol.AuraWireJson
import dev.aura.mobile.protocol.InboxEffectChallengeRequest
import dev.aura.mobile.protocol.InboxEffectChallengeResponse
import dev.aura.mobile.protocol.InboxEffectMarkRequest
import dev.aura.mobile.protocol.InboxEffectMarkResponse
import dev.aura.mobile.protocol.InboxItemResponse
import dev.aura.mobile.protocol.InboxListResponse
import dev.aura.mobile.protocol.InboxSeenRequest
import dev.aura.mobile.protocol.CancelTurnResponse
import dev.aura.mobile.protocol.CanvasActionRequest
import dev.aura.mobile.protocol.CanvasActionResponse
import dev.aura.mobile.protocol.CanvasInteractRequest
import dev.aura.mobile.protocol.CanvasInteractResponse
import dev.aura.mobile.protocol.CanvasPanel
import dev.aura.mobile.protocol.CanvasPanelEnvelope
import dev.aura.mobile.protocol.CanvasPanelsResponse
import dev.aura.mobile.protocol.ClarificationView
import dev.aura.mobile.protocol.CommandCatalog
import dev.aura.mobile.protocol.CommandCatalogFetchResult
import dev.aura.mobile.protocol.CommandResponsePayload
import dev.aura.mobile.protocol.ConfigApplyRequest
import dev.aura.mobile.protocol.ConfigApplyResponse
import dev.aura.mobile.protocol.ConfigChallengeRequest
import dev.aura.mobile.protocol.ConfigChallengeResponse
import dev.aura.mobile.protocol.ConfigDocumentResponse
import dev.aura.mobile.protocol.ConfigImportRequest
import dev.aura.mobile.protocol.ConfigPatchPlan
import dev.aura.mobile.protocol.ConfigRevisionsResponse
import dev.aura.mobile.protocol.ConfigRollbackRequest
import dev.aura.mobile.protocol.ConfigSchemaFetchResult
import dev.aura.mobile.protocol.ConfigValidateRequest
import dev.aura.mobile.protocol.AddProjectFolderRequest
import dev.aura.mobile.protocol.ArchiveProjectRequest
import dev.aura.mobile.protocol.ContinueSessionResponse
import dev.aura.mobile.protocol.CreateProjectRequest
import dev.aura.mobile.protocol.CreateSessionRequest
import dev.aura.mobile.protocol.CreateSessionResponse
import dev.aura.mobile.protocol.DeleteProjectResponse
import dev.aura.mobile.protocol.DesktopCompileSkillRequest
import dev.aura.mobile.protocol.DesktopCompileSkillResponse
import dev.aura.mobile.protocol.DesktopNodesResponse
import dev.aura.mobile.protocol.DesktopPanicAllResponse
import dev.aura.mobile.protocol.DesktopSessionModeRequest
import dev.aura.mobile.protocol.DesktopSessionModeResponse
import dev.aura.mobile.protocol.DesktopSessionsResponse
import dev.aura.mobile.protocol.DeleteSessionResponse
import dev.aura.mobile.protocol.IdentityProof
import dev.aura.mobile.protocol.IssuePairCodeRequest
import dev.aura.mobile.protocol.IssuePairCodeResponse
import dev.aura.mobile.protocol.ListApprovalsResponse
import dev.aura.mobile.protocol.ListClarificationsResponse
import dev.aura.mobile.protocol.ListProjectsResponse
import dev.aura.mobile.protocol.ListSessionsResponse
import dev.aura.mobile.protocol.MemoryAboutTimezoneResponse
import dev.aura.mobile.protocol.NodeArtifactUploadResponse
import dev.aura.mobile.protocol.NodeAuditResponse
import dev.aura.mobile.protocol.NodeCapabilitiesResponse
import dev.aura.mobile.protocol.NodeCapabilityDisableRequest
import dev.aura.mobile.protocol.NodeCapabilityDisableResponse
import dev.aura.mobile.protocol.NodeCapabilityEnableRequest
import dev.aura.mobile.protocol.NodeCapabilityEnableResponse
import dev.aura.mobile.protocol.NodeEventBatchRequest
import dev.aura.mobile.protocol.NodeEventBatchResponse
import dev.aura.mobile.protocol.NodeEventFrame
import dev.aura.mobile.protocol.NodePanicResponse
import dev.aura.mobile.protocol.NodeResumeRequest
import dev.aura.mobile.protocol.NodeResumeResponse
import dev.aura.mobile.protocol.NodeTargetsResponse
import dev.aura.mobile.protocol.NodeWorkspaceApproveResponse
import dev.aura.mobile.protocol.NodeWorkspaceDisableResponse
import dev.aura.mobile.protocol.OperationChallengeRequest
import dev.aura.mobile.protocol.OperationChallengeView
import dev.aura.mobile.protocol.OperationExecuteOutcome
import dev.aura.mobile.protocol.OperationExecuteRequest
import dev.aura.mobile.protocol.OperationPreviewRequest
import dev.aura.mobile.protocol.OperationPreviewStaleException
import dev.aura.mobile.protocol.OperationPreviewView
import dev.aura.mobile.protocol.OperationResultView
import dev.aura.mobile.protocol.PairRedeemRequest
import dev.aura.mobile.protocol.PairRedeemResponse
import dev.aura.mobile.protocol.PairStatusResponse
import dev.aura.mobile.protocol.PatchSessionResponse
import dev.aura.mobile.protocol.RelayStatusResponse
import dev.aura.mobile.protocol.PersonaCapabilitiesCatalog
import dev.aura.mobile.protocol.PluginOAuthCompleteRequest
import dev.aura.mobile.protocol.PluginOAuthCompleteResponse
import dev.aura.mobile.protocol.PluginOAuthStartRequest
import dev.aura.mobile.protocol.PluginOAuthStartResponse
import dev.aura.mobile.protocol.PluginsCatalogResponse
import dev.aura.mobile.protocol.PersonasResponse
import dev.aura.mobile.protocol.PreviewStaleEnvelope
import dev.aura.mobile.protocol.ProjectEnvelopeResponse
import dev.aura.mobile.protocol.ProjectFolderEnvelopeResponse
import dev.aura.mobile.protocol.PushAckRequest
import dev.aura.mobile.protocol.PushGatewayRegisterRequest
import dev.aura.mobile.protocol.PushGatewayRegisterResponse
import dev.aura.mobile.protocol.PushOptionsResponse
import dev.aura.mobile.protocol.PushRegistrationRequest
import dev.aura.mobile.protocol.PushRegistrationResponse
import dev.aura.mobile.protocol.PushTestResponse
import dev.aura.mobile.protocol.ResolveApprovalRequest
import dev.aura.mobile.protocol.ResolveApprovalResponse
import dev.aura.mobile.protocol.ReviewerPauseResult
import dev.aura.mobile.protocol.ReviewerResumeChallengeResponse
import dev.aura.mobile.protocol.ReviewerResumeRequest
import dev.aura.mobile.protocol.ReviewerRuleUndoRequest
import dev.aura.mobile.protocol.ReviewerRuleUndoResult
import dev.aura.mobile.protocol.RotateResponse
import dev.aura.mobile.protocol.SecretDeleteRequest
import dev.aura.mobile.protocol.SecretDeleteResponse
import dev.aura.mobile.protocol.SecretWriteRequest
import dev.aura.mobile.protocol.SendMessageOutcome
import dev.aura.mobile.protocol.SendMessageRequest
import dev.aura.mobile.protocol.SendMessageResponse
import dev.aura.mobile.protocol.SessionEventsResponse
import dev.aura.mobile.protocol.SetDeliveryModeRequest
import dev.aura.mobile.protocol.SetDeliveryModeResponse
import dev.aura.mobile.protocol.SetSessionTitleRequest
import dev.aura.mobile.protocol.SetSessionTitleResponse
import dev.aura.mobile.protocol.AiCheckRequest
import dev.aura.mobile.protocol.AiCheckResponse
import dev.aura.mobile.protocol.AiLocalResponse
import dev.aura.mobile.protocol.SetupClaimRequest
import dev.aura.mobile.protocol.SetupClaimResponse
import dev.aura.mobile.protocol.SetupFinishRequest
import dev.aura.mobile.protocol.SetupFinishResponse
import dev.aura.mobile.protocol.SetupProgressResponse
import dev.aura.mobile.protocol.SetupStatusResponse
import dev.aura.mobile.protocol.StationGrantChallengeRequest
import dev.aura.mobile.protocol.StationGrantChallengeResponse
import dev.aura.mobile.protocol.SystemRestartRequest
import dev.aura.mobile.protocol.SystemRestartResponse
import dev.aura.mobile.protocol.ClientUpgradeRequiredEnvelope
import dev.aura.mobile.protocol.ClientUpgradeRequiredException
import dev.aura.mobile.protocol.SystemCapabilitiesResponse
import dev.aura.mobile.protocol.SystemUpdateApplyRequest
import dev.aura.mobile.protocol.SystemUpdateChallengeRequest
import dev.aura.mobile.protocol.SystemUpdateChallengeResponse
import dev.aura.mobile.protocol.SystemUpdateCheckResponse
import dev.aura.mobile.protocol.SystemUpdateJobAcceptedResponse
import dev.aura.mobile.protocol.SystemUpdateRollbackRequest
import dev.aura.mobile.protocol.SystemUpdateStatusResponse
import dev.aura.mobile.protocol.TeamGroup
import dev.aura.mobile.protocol.TeamGroupsResponse
import dev.aura.mobile.protocol.TeamTaskDetailResponse
import dev.aura.mobile.protocol.DiscoverModelsRequest
import dev.aura.mobile.protocol.DiscoverModelsResponse
import dev.aura.mobile.protocol.TestConnectionRequest
import dev.aura.mobile.protocol.TestConnectionResponse
import dev.aura.mobile.protocol.UpdateProjectFolderRequest
import dev.aura.mobile.protocol.UpdateProjectRequest
import dev.aura.mobile.protocol.ValidatePathRequest
import dev.aura.mobile.protocol.ValidatePathResponse
import dev.aura.mobile.protocol.ClientErrorDeleteResponse
import dev.aura.mobile.protocol.ClientErrorDetailResponse
import dev.aura.mobile.protocol.ClientErrorIntakeRequest
import dev.aura.mobile.protocol.ClientErrorIntakeResponse
import dev.aura.mobile.protocol.ClientErrorListResponse
import dev.aura.mobile.protocol.ClientErrorPromoteRequest
import dev.aura.mobile.protocol.ClientErrorPromoteResponse
import dev.aura.mobile.protocol.ClientErrorStatusUpdateRequest
import dev.aura.mobile.protocol.ClientErrorStatusUpdateResponse
import dev.aura.mobile.protocol.LegacySecretsResponse
import dev.aura.mobile.protocol.SecretMigrateRequest
import dev.aura.mobile.protocol.SecretMigrateResponse
import dev.aura.mobile.protocol.VaultSecretMeta
import dev.aura.mobile.protocol.VaultSecretsResponse
import dev.aura.mobile.protocol.WebQrLoginApproveRequest
import dev.aura.mobile.protocol.WebQrLoginInspectResponse
import dev.aura.mobile.protocol.WebQrLoginStateResponse
import dev.aura.mobile.protocol.WebSessionRevokeResponse
import dev.aura.mobile.protocol.WebSessionsListResponse
import dev.aura.mobile.protocol.WebSessionsRevokeAllResponse
import kotlinx.serialization.json.JsonElement
import kotlinx.serialization.json.JsonNull
import kotlinx.serialization.json.JsonObject
import kotlinx.serialization.json.JsonPrimitive
import kotlinx.serialization.json.contentOrNull
import io.ktor.client.HttpClient
import io.ktor.client.engine.HttpClientEngine
import io.ktor.client.plugins.DefaultRequest
import io.ktor.client.plugins.HttpTimeout
import io.ktor.client.plugins.timeout
import io.ktor.client.plugins.contentnegotiation.ContentNegotiation
import io.ktor.client.plugins.websocket.WebSockets
import io.ktor.client.request.delete
import io.ktor.client.request.get
import io.ktor.client.request.header
import io.ktor.client.request.parameter
import io.ktor.client.request.patch
import io.ktor.client.request.post
import io.ktor.client.request.put
import io.ktor.client.request.setBody
import io.ktor.client.statement.HttpResponse
import io.ktor.client.statement.bodyAsBytes
import io.ktor.client.statement.bodyAsText
import io.ktor.http.ContentType
import io.ktor.http.HttpHeaders
import io.ktor.http.contentType
import io.ktor.http.encodeURLPathPart
import io.ktor.http.isSuccess
import io.ktor.serialization.kotlinx.json.json

expect fun createPlatformHttpEngine(): HttpClientEngine

class AuraApiClient(
    engine: HttpClientEngine = createPlatformHttpEngine(),
    private val onUnexpectedError: ((statusCode: Int, errorCode: String, path: String, message: String) -> Unit)? = null,
    private val clientPlatform: String = ClientRuntimeInfo.platform,
    private val clientVersion: String = ClientRuntimeInfo.versionName,
    private val onClientUpgradeRequired: ((ClientUpgradeRequiredException) -> Unit)? = null,
    private val onDeviceRevoked: suspend () -> Unit = {},
) {
    companion object {
        const val HEADER_CLIENT_PLATFORM: String = "X-Aura-Client-Platform"
        const val HEADER_CLIENT_VERSION: String = "X-Aura-Client-Version"
        const val MAX_ATTACHMENT_BYTES: Int = 25 * 1024 * 1024
        const val HTTP_CONNECT_TIMEOUT_MS: Long = 15_000L
        const val HTTP_REQUEST_TIMEOUT_MS: Long = 30_000L
        const val HTTP_SOCKET_TIMEOUT_MS: Long = 60_000L
        const val HTTP_AI_CHECK_TIMEOUT_MS: Long = 200_000L
        const val HTTP_UPLOAD_REQUEST_TIMEOUT_MS: Long = 300_000L
        const val WS_PING_INTERVAL_SECONDS: Long = 30L
    }

    internal val httpClient: HttpClient = HttpClient(engine) {
        install(DefaultRequest) {
            if (clientPlatform.isNotBlank()) {
                header(HEADER_CLIENT_PLATFORM, clientPlatform)
            }
            if (clientVersion.isNotBlank()) {
                header(HEADER_CLIENT_VERSION, clientVersion)
            }
        }
        install(HttpTimeout) {
            connectTimeoutMillis = HTTP_CONNECT_TIMEOUT_MS
            requestTimeoutMillis = HTTP_REQUEST_TIMEOUT_MS
            socketTimeoutMillis = HTTP_SOCKET_TIMEOUT_MS
        }
        install(ContentNegotiation) {
            json(AuraWireJson)
        }
        install(WebSockets)
        expectSuccess = false
    }

    fun close() {
        httpClient.close()
    }

    suspend fun getIdentity(baseUrl: String, nonceHex: String): IdentityProof {
        val canonical = CanonicalBaseUrl.normalize(baseUrl)
        val url = "$canonical/v1/app/identity"
        val response = httpClient.get(url) {
            parameter("nonce", nonceHex)
            parameter("origin", canonical)
        }
        return decodeOrThrow(response)
    }

    suspend fun getRelayStatus(
        baseUrl: String,
        credential: String,
    ): RelayStatusResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/relay/status"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        return decodeOrThrow(response)
    }

    suspend fun issuePairCode(
        baseUrl: String,
        credential: String,
        request: IssuePairCodeRequest,
    ): IssuePairCodeResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/pair/code"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(IssuePairCodeRequest.serializer(), request))
        }
        return decodeOrThrow(response)
    }

    suspend fun redeemPairing(baseUrl: String, request: PairRedeemRequest): PairRedeemResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/pair/redeem"
        val response = httpClient.post(url) {
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(PairRedeemRequest.serializer(), request))
        }
        return decodeOrThrow(response)
    }

    suspend fun pollPairingStatus(
        baseUrl: String,
        requestId: String,
        pollToken: String,
    ): PairStatusResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/pair/status/$requestId"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $pollToken")
        }
        return decodeOrThrow(response)
    }

    suspend fun rotateCredential(
        baseUrl: String,
        credential: String,
        idempotencyKey: String? = null,
    ): RotateResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/auth/rotate"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            if (!idempotencyKey.isNullOrBlank()) {
                header("Idempotency-Key", idempotencyKey)
            }
        }
        return decodeOrThrow(response)
    }

    suspend fun getPushOptions(
        baseUrl: String,
        credential: String,
    ): PushOptionsResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/device/push/options"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        return decodeOrThrow(response)
    }

    suspend fun registerPush(
        baseUrl: String,
        credential: String,
        request: PushRegistrationRequest,
    ): PushRegistrationResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/device/push"
        val response = httpClient.put(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(PushRegistrationRequest.serializer(), request))
        }
        return decodeOrThrow(response)
    }

    suspend fun unregisterPush(baseUrl: String, credential: String) {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/device/push"
        val response = httpClient.delete(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        if (!response.status.isSuccess()) {
            throwParsedError(response)
        }
    }

    suspend fun clearDevicePush(
        baseUrl: String,
        credential: String,
        deviceId: String,
    ) {
        val cleanId = deviceId.trim()
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/devices/$cleanId/push"
        val response = httpClient.delete(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        if (!response.status.isSuccess()) {
            throwParsedError(response)
        }
    }

    suspend fun ackPushDelivery(
        baseUrl: String,
        credential: String,
        deliveryId: String,
        shown: Boolean,
    ) {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/device/push/ack"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(PushAckRequest.serializer(), PushAckRequest(deliveryId, shown)))
        }
        if (!response.status.isSuccess()) {
            throwParsedError(response)
        }
    }

    suspend fun sendPushTest(
        baseUrl: String,
        credential: String,
        deviceId: String,
    ): PushTestResponse {
        val cleanId = deviceId.trim()
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/devices/$cleanId/push/test"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        return decodeOrThrow(response)
    }

    suspend fun registerWithPushGateway(
        gatewayUrl: String,
        token: String,
        projectId: String,
        serverKeyB64Url: String,
    ): PushGatewayRegisterResponse {
        val base = CanonicalBaseUrl.normalize(gatewayUrl)
        val isHttps = base.startsWith("https://")
        val isLoopbackHttp = if (base.startsWith("http://")) {
            val rest = base.removePrefix("http://")
            val authority = rest.substringBefore('/')
            val host = if (authority.startsWith('[')) {
                authority.substringBefore(']') + "]"
            } else {
                authority.substringBefore(':')
            }.lowercase()
            host == "localhost" || host == "127.0.0.1" || host == "[::1]" || host.startsWith("127.")
        } else {
            false
        }
        require(isHttps || isLoopbackHttp) { "Push gateway URL must use https://" }
        val url = "$base/v1/push/register"
        val response = httpClient.post(url) {
            contentType(ContentType.Application.Json)
            setBody(
                AuraWireJson.encodeToString(
                    PushGatewayRegisterRequest.serializer(),
                    PushGatewayRegisterRequest(
                        token = token,
                        projectId = projectId,
                        serverKey = serverKeyB64Url,
                    ),
                ),
            )
        }
        return decodeOrThrow(response)
    }

    suspend fun listPersonas(baseUrl: String, credential: String): PersonasResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/personas"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        return decodeOrThrow(response)
    }

    suspend fun getPersonaCapabilitiesCatalog(
        baseUrl: String,
        credential: String,
    ): PersonaCapabilitiesCatalog {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/personas/capabilities-catalog"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        return decodeOrThrow(response)
    }

    suspend fun getPluginsCatalog(
        baseUrl: String,
        credential: String,
    ): PluginsCatalogResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/plugins/catalog"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        return decodeOrThrow(response)
    }

    suspend fun startPluginOAuth(
        baseUrl: String,
        credential: String,
        pluginId: String,
        preferPaste: Boolean = false,
    ): PluginOAuthStartResponse {
        val encodedId = pluginId.encodeURLPathPart()
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/plugins/$encodedId/oauth/start"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(
                AuraWireJson.encodeToString(
                    PluginOAuthStartRequest.serializer(),
                    PluginOAuthStartRequest(preferPaste = preferPaste),
                ),
            )
        }
        return decodeOrThrow(response)
    }

    suspend fun completePluginOAuth(
        baseUrl: String,
        credential: String,
        pluginId: String,
        request: PluginOAuthCompleteRequest,
    ): PluginOAuthCompleteResponse {
        val encodedId = pluginId.encodeURLPathPart()
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/plugins/$encodedId/oauth/complete"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(PluginOAuthCompleteRequest.serializer(), request))
        }
        return decodeOrThrow(response)
    }

    suspend fun listSessions(
        baseUrl: String,
        credential: String,
        limit: Int = 50,
        agentId: String? = null,
        origin: String? = null,
        cursor: String? = null,
        projectId: String? = null,
    ): ListSessionsResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/sessions"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            parameter("limit", limit.coerceIn(1, 100))
            if (!agentId.isNullOrBlank()) parameter("agent_id", agentId)
            if (!origin.isNullOrBlank()) parameter("origin", origin)
            if (!cursor.isNullOrBlank()) parameter("cursor", cursor)
            if (!projectId.isNullOrBlank()) parameter("project_id", projectId)
        }
        return decodeOrThrow(response)
    }

    suspend fun createSession(
        baseUrl: String,
        credential: String,
        request: CreateSessionRequest = CreateSessionRequest(),
    ): CreateSessionResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/sessions"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(CreateSessionRequest.serializer(), request))
        }
        return decodeOrThrow(response)
    }

    suspend fun listSessionEvents(
        baseUrl: String,
        credential: String,
        sessionId: String,
        afterSeq: Long = 0,
        limit: Int = 100,
        beforeSeq: Long? = null,
        tail: Boolean = false,
    ): SessionEventsResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/sessions/$sessionId/events"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            when {
                tail -> parameter("tail", 1)
                beforeSeq != null && beforeSeq > 0 -> parameter("before_seq", beforeSeq)
                afterSeq > 0 -> parameter("after_seq", afterSeq)
            }
            parameter("limit", limit.coerceIn(1, 500))
        }
        return decodeOrThrow(response)
    }

    suspend fun continueSession(
        baseUrl: String,
        credential: String,
        sessionId: String,
        idempotencyKey: String? = null,
    ): ContinueSessionResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/sessions/$sessionId/continue"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            if (!idempotencyKey.isNullOrBlank()) {
                header("Idempotency-Key", idempotencyKey)
            }
        }
        return decodeOrThrow(response)
    }

    suspend fun sendMessage(
        baseUrl: String,
        credential: String,
        sessionId: String,
        request: SendMessageRequest,
        idempotencyKey: String,
    ): SendMessageResponse {
        val outcome = sendMessageOutcome(baseUrl, credential, sessionId, request, idempotencyKey)
        return when (outcome) {
            is SendMessageOutcome.Turn -> outcome.response
            is SendMessageOutcome.Command -> SendMessageResponse(
                kind = outcome.response.kind,
                turnId = outcome.response.commandId,
                sessionId = outcome.response.sessionId.ifBlank { sessionId },
                state = "completed",
            )
            is SendMessageOutcome.CommandAsync -> SendMessageResponse(
                kind = outcome.response.kind,
                turnId = outcome.response.commandId,
                sessionId = outcome.response.sessionId.ifBlank { sessionId },
                state = "accepted",
            )
        }
    }

    suspend fun sendMessageOutcome(
        baseUrl: String,
        credential: String,
        sessionId: String,
        request: SendMessageRequest,
        idempotencyKey: String,
    ): SendMessageOutcome {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/sessions/$sessionId/messages"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            header("Idempotency-Key", idempotencyKey)
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(SendMessageRequest.serializer(), request))
        }
        if (!response.status.isSuccess()) {
            throwParsedError(response)
        }
        val raw = response.bodyAsText()
        val obj = runCatching { AuraWireJson.parseToJsonElement(raw) as? JsonObject }.getOrNull()
        val kind = (obj?.get("kind") as? JsonPrimitive)?.contentOrNull
        return when (kind) {
            "command" -> SendMessageOutcome.Command(
                AuraWireJson.decodeFromString(CommandResponsePayload.serializer(), raw),
            )
            "command_async" -> SendMessageOutcome.CommandAsync(
                AuraWireJson.decodeFromString(CommandResponsePayload.serializer(), raw),
            )
            else -> SendMessageOutcome.Turn(
                AuraWireJson.decodeFromString(SendMessageResponse.serializer(), raw),
            )
        }
    }

    suspend fun getCommandCatalog(
        baseUrl: String,
        credential: String,
        ifNoneMatch: String? = null,
    ): CommandCatalogFetchResult {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/commands"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            if (!ifNoneMatch.isNullOrBlank()) {
                header(HttpHeaders.IfNoneMatch, ifNoneMatch)
            }
        }
        if (response.status.value == 304) {
            return CommandCatalogFetchResult.NotModified
        }
        val catalog: CommandCatalog = decodeOrThrow(response)
        val etag = response.headers[HttpHeaders.ETag].orEmpty()
        return CommandCatalogFetchResult.Updated(etag = etag, catalog = catalog)
    }

    suspend fun previewOperation(
        baseUrl: String,
        credential: String,
        operationId: String,
        request: OperationPreviewRequest = OperationPreviewRequest(),
    ): OperationPreviewView {
        require('/' !in operationId && operationId.isNotBlank()) { "invalid operation_id" }
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/operations/$operationId/preview"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(OperationPreviewRequest.serializer(), request))
        }
        return decodeOrThrow(response)
    }

    suspend fun createOperationChallenge(
        baseUrl: String,
        credential: String,
        operationId: String,
        request: OperationChallengeRequest,
    ): OperationChallengeView {
        require('/' !in operationId && operationId.isNotBlank()) { "invalid operation_id" }
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/operations/$operationId/challenge"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(OperationChallengeRequest.serializer(), request))
        }
        return decodeOrThrow(response)
    }

    suspend fun executeOperation(
        baseUrl: String,
        credential: String,
        operationId: String,
        request: OperationExecuteRequest = OperationExecuteRequest(),
        idempotencyKey: String? = null,
    ): OperationExecuteOutcome {
        require('/' !in operationId && operationId.isNotBlank()) { "invalid operation_id" }
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/operations/$operationId"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            if (!idempotencyKey.isNullOrBlank()) {
                header("Idempotency-Key", idempotencyKey)
            }
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(OperationExecuteRequest.serializer(), request))
        }
        if (response.status.value == 409) {
            val raw = runCatching { response.bodyAsText() }.getOrDefault("")
            val stale = runCatching {
                AuraWireJson.decodeFromString(PreviewStaleEnvelope.serializer(), raw)
            }.getOrNull()
            if (stale != null && stale.error.code == "preview_stale") {
                throw OperationPreviewStaleException(
                    refreshedPreview = stale.preview,
                    message = stale.error.message.ifBlank { "The preview changed; please review it again." },
                )
            }
            val envelope = runCatching {
                AuraWireJson.decodeFromString(ApiErrorEnvelope.serializer(), raw)
            }.getOrNull()
            throw AppApiException(
                statusCode = 409,
                errorCode = envelope?.error?.code ?: stale?.error?.code ?: "conflict",
                message = envelope?.error?.message ?: stale?.error?.message ?: raw.ifBlank { "HTTP 409" },
            )
        }
        if (!response.status.isSuccess()) {
            throwParsedError(response)
        }
        val raw = response.bodyAsText()
        val obj = runCatching { AuraWireJson.parseToJsonElement(raw) as? JsonObject }.getOrNull()
        val kind = (obj?.get("kind") as? JsonPrimitive)?.contentOrNull
        return if (kind == "operation_async" || response.status.value == 202) {
            OperationExecuteOutcome.Async(
                AuraWireJson.decodeFromString(CommandResponsePayload.serializer(), raw),
            )
        } else {
            OperationExecuteOutcome.Completed(
                AuraWireJson.decodeFromString(OperationResultView.serializer(), raw),
            )
        }
    }

    suspend fun updateSessionProject(
        baseUrl: String,
        credential: String,
        sessionId: String,
        projectId: String?,
    ): PatchSessionResponse {
        val encodedSession = encodeSafeSessionPath(sessionId)
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/sessions/$encodedSession"
        val cleanProjectId = projectId?.trim()?.takeIf { it.isNotEmpty() }
        val payload = JsonObject(
            mapOf("project_id" to if (cleanProjectId == null) JsonNull else JsonPrimitive(cleanProjectId)),
        )
        val response = httpClient.patch(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(JsonObject.serializer(), payload))
        }
        return decodeOrThrow(response)
    }

    suspend fun updateSessionSecurity(
        baseUrl: String,
        credential: String,
        sessionId: String,
        approvalModePresent: Boolean = false,
        approvalMode: String? = null,
        sandboxModePresent: Boolean = false,
        sandboxMode: String? = null,
        sandboxTtl: String? = null,
    ): PatchSessionResponse {
        val encodedSession = encodeSafeSessionPath(sessionId)
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/sessions/$encodedSession"
        val fields = mutableMapOf<String, JsonElement>()
        if (approvalModePresent) {
            val clean = approvalMode?.trim()?.takeIf { it.isNotEmpty() }
            fields["approval_mode"] = if (clean == null) JsonNull else JsonPrimitive(clean)
        }
        if (sandboxModePresent) {
            val clean = sandboxMode?.trim()?.takeIf { it.isNotEmpty() }
            fields["sandbox_mode"] = if (clean == null) JsonNull else JsonPrimitive(clean)
        }
        val cleanTtl = sandboxTtl?.trim()?.takeIf { it.isNotEmpty() }
        if (cleanTtl != null) {
            fields["sandbox_ttl"] = JsonPrimitive(cleanTtl)
        }
        val payload = JsonObject(fields)
        val response = httpClient.patch(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(JsonObject.serializer(), payload))
        }
        return decodeOrThrow(response)
    }

    suspend fun listProjects(
        baseUrl: String,
        credential: String,
        includeArchived: Boolean = false,
    ): ListProjectsResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/projects"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            if (includeArchived) {
                parameter("include_archived", "1")
            }
        }
        return decodeOrThrow(response)
    }

    suspend fun validateProjectPath(
        baseUrl: String,
        credential: String,
        request: ValidatePathRequest,
    ): ValidatePathResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/projects/validate-path"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(ValidatePathRequest.serializer(), request))
        }
        return decodeOrThrow(response)
    }

    suspend fun requestStationGrantChallenge(
        baseUrl: String,
        credential: String,
        request: StationGrantChallengeRequest,
    ): StationGrantChallengeResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/projects/station-grant-challenge"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(StationGrantChallengeRequest.serializer(), request))
        }
        return decodeOrThrow(response)
    }

    suspend fun createProject(
        baseUrl: String,
        credential: String,
        request: CreateProjectRequest,
    ): ProjectEnvelopeResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/projects"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(CreateProjectRequest.serializer(), request))
        }
        return decodeOrThrow(response)
    }

    suspend fun updateProject(
        baseUrl: String,
        credential: String,
        projectId: String,
        request: UpdateProjectRequest,
    ): ProjectEnvelopeResponse {
        val safeId = requireSafePathSegment(projectId, "project_id")
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/projects/$safeId"
        val response = httpClient.patch(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(UpdateProjectRequest.serializer(), request))
        }
        return decodeOrThrow(response)
    }

    suspend fun archiveProject(
        baseUrl: String,
        credential: String,
        projectId: String,
        archived: Boolean,
    ): ProjectEnvelopeResponse {
        val safeId = requireSafePathSegment(projectId, "project_id")
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/projects/$safeId/archive"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(ArchiveProjectRequest.serializer(), ArchiveProjectRequest(archived)))
        }
        return decodeOrThrow(response)
    }

    suspend fun deleteProject(
        baseUrl: String,
        credential: String,
        projectId: String,
    ): DeleteProjectResponse {
        val safeId = requireSafePathSegment(projectId, "project_id")
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/projects/$safeId"
        val response = httpClient.delete(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        return decodeOrThrow(response)
    }

    suspend fun addProjectFolder(
        baseUrl: String,
        credential: String,
        projectId: String,
        request: AddProjectFolderRequest,
    ): ProjectFolderEnvelopeResponse {
        val safeId = requireSafePathSegment(projectId, "project_id")
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/projects/$safeId/folders"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(AddProjectFolderRequest.serializer(), request))
        }
        return decodeOrThrow(response)
    }

    suspend fun updateProjectFolder(
        baseUrl: String,
        credential: String,
        projectId: String,
        folderId: String,
        request: UpdateProjectFolderRequest,
    ): ProjectFolderEnvelopeResponse {
        val safeProjectId = requireSafePathSegment(projectId, "project_id")
        val safeFolderId = requireSafePathSegment(folderId, "folder_id")
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/projects/$safeProjectId/folders/$safeFolderId"
        val response = httpClient.patch(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(UpdateProjectFolderRequest.serializer(), request))
        }
        return decodeOrThrow(response)
    }

    suspend fun deleteProjectFolder(
        baseUrl: String,
        credential: String,
        projectId: String,
        folderId: String,
    ): ProjectEnvelopeResponse {
        val safeProjectId = requireSafePathSegment(projectId, "project_id")
        val safeFolderId = requireSafePathSegment(folderId, "folder_id")
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/projects/$safeProjectId/folders/$safeFolderId"
        val response = httpClient.delete(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        return decodeOrThrow(response)
    }

    suspend fun setDeliveryMode(
        baseUrl: String,
        credential: String,
        sessionId: String,
        mode: String,
    ): SetDeliveryModeResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/sessions/$sessionId/mode"
        val response = httpClient.patch(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(SetDeliveryModeRequest.serializer(), SetDeliveryModeRequest(mode)))
        }
        return decodeOrThrow(response)
    }

    suspend fun setSessionTitle(
        baseUrl: String,
        credential: String,
        sessionId: String,
        title: String,
    ): SetSessionTitleResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/sessions/$sessionId/title"
        val response = httpClient.patch(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(SetSessionTitleRequest.serializer(), SetSessionTitleRequest(title)))
        }
        return decodeOrThrow(response)
    }

    suspend fun deleteSession(
        baseUrl: String,
        credential: String,
        sessionId: String,
        cascadeForks: Boolean = false,
    ): DeleteSessionResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/sessions/$sessionId"
        val response = httpClient.delete(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            if (cascadeForks) {
                parameter("cascade_forks", "true")
            }
        }
        return decodeOrThrow(response)
    }

    suspend fun cancelTurn(
        baseUrl: String,
        credential: String,
        sessionId: String,
    ): CancelTurnResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/sessions/$sessionId/cancel"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        return decodeOrThrow(response)
    }

    suspend fun uploadAttachment(
        baseUrl: String,
        credential: String,
        sessionId: String,
        uploadKey: String,
        filename: String,
        mimeType: String,
        bytes: ByteArray,
    ): AttachmentUploadResponse {
        require(bytes.isNotEmpty()) { "attachment must not be empty" }
        require(bytes.size <= MAX_ATTACHMENT_BYTES) {
            "attachment exceeds $MAX_ATTACHMENT_BYTES byte limit"
        }
        val sha256Hex = HexCodec.encodeLower(PlatformCrypto.sha256(bytes))
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/attachments"
        val response = httpClient.post(url) {
            timeout {
                requestTimeoutMillis = HTTP_UPLOAD_REQUEST_TIMEOUT_MS
                socketTimeoutMillis = HTTP_UPLOAD_REQUEST_TIMEOUT_MS
            }
            header(HttpHeaders.Authorization, "Bearer $credential")
            header("X-Aura-Session", sessionId)
            header("X-Aura-Upload-Key", uploadKey)
            header("X-Aura-Content-SHA256", sha256Hex)
            header("X-Aura-Filename", filename)
            header(HttpHeaders.ContentType, mimeType)
            setBody(bytes)
        }
        return decodeOrThrow(response)
    }

    suspend fun downloadAttachment(
        baseUrl: String,
        credential: String,
        artifactId: String,
    ): ByteArray {
        require('/' !in artifactId && artifactId.isNotBlank()) { "invalid artifact_id" }
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/attachments/$artifactId"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        if (!response.status.isSuccess()) {
            throwParsedError(response)
        }
        return response.bodyAsBytes()
    }

    suspend fun listApprovals(baseUrl: String, credential: String): ListApprovalsResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/approvals"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        return decodeOrThrow(response)
    }

    suspend fun getApproval(baseUrl: String, credential: String, tokenId: String): ApprovalCardView {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/approvals/$tokenId"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        return decodeOrThrow(response)
    }

    suspend fun createApprovalChallenge(
        baseUrl: String,
        credential: String,
        tokenId: String,
        action: String? = null,
    ): ApprovalChallengeResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/approvals/$tokenId/challenge"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            val cleanAction = action?.trim()?.takeIf { it.isNotEmpty() }
            if (cleanAction != null) {
                contentType(ContentType.Application.Json)
                setBody(
                    AuraWireJson.encodeToString(
                        ApprovalChallengeRequest.serializer(),
                        ApprovalChallengeRequest(action = cleanAction),
                    ),
                )
            }
        }
        return decodeOrThrow(response)
    }

    suspend fun getInbox(
        baseUrl: String,
        credential: String,
        view: String = "needs",
        sessionId: String? = null,
        cursor: String? = null,
        limit: Int = 50,
    ): InboxListResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/inbox"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            if (view.isNotBlank() && view != "needs") {
                parameter("view", view)
            }
            if (!sessionId.isNullOrBlank()) {
                parameter("session_id", sessionId)
            }
            if (!cursor.isNullOrBlank()) {
                parameter("cursor", cursor)
            }
            parameter("limit", limit.coerceIn(1, 50))
        }
        return decodeOrThrow(response)
    }

    suspend fun getInboxItem(
        baseUrl: String,
        credential: String,
        kind: String,
        id: String,
    ): InboxItemResponse {
        val encodedKind = kind.trim().encodeURLPathPart()
        val encodedId = id.trim().encodeURLPathPart()
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/inbox/$encodedKind/$encodedId"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        return decodeOrThrow(response)
    }

    suspend fun markInboxSeen(
        baseUrl: String,
        credential: String,
        request: InboxSeenRequest,
    ) {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/inbox/seen"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(InboxSeenRequest.serializer(), request))
        }
        if (!response.status.isSuccess()) {
            throwParsedError(response)
        }
    }

    suspend fun challengeInboxEffect(
        baseUrl: String,
        credential: String,
        id: String,
        outcome: String,
    ): InboxEffectChallengeResponse {
        val encodedId = id.trim().encodeURLPathPart()
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/inbox/effects/$encodedId/challenge"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(
                AuraWireJson.encodeToString(
                    InboxEffectChallengeRequest.serializer(),
                    InboxEffectChallengeRequest(outcome = outcome),
                ),
            )
        }
        return decodeOrThrow(response)
    }

    suspend fun markInboxEffect(
        baseUrl: String,
        credential: String,
        id: String,
        request: InboxEffectMarkRequest,
    ): InboxEffectMarkResponse {
        val encodedId = id.trim().encodeURLPathPart()
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/inbox/effects/$encodedId/mark"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(InboxEffectMarkRequest.serializer(), request))
        }
        return decodeOrThrow(response)
    }

    suspend fun resolveApproval(
        baseUrl: String,
        credential: String,
        tokenId: String,
        request: ResolveApprovalRequest,
    ): ResolveApprovalResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/approvals/$tokenId/resolve"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(ResolveApprovalRequest.serializer(), request))
        }
        return decodeOrThrow(response)
    }

    suspend fun listClarifications(baseUrl: String, credential: String): ListClarificationsResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/clarifications"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        return decodeOrThrow(response)
    }

    suspend fun getClarification(baseUrl: String, credential: String, tokenId: String): ClarificationView {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/clarifications/$tokenId"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        return decodeOrThrow(response)
    }

    suspend fun answerClarification(
        baseUrl: String,
        credential: String,
        tokenId: String,
        request: AnswerClarificationRequest,
    ): AnswerClarificationResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/clarifications/$tokenId/answer"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(AnswerClarificationRequest.serializer(), request))
        }
        return decodeOrThrow(response)
    }

    suspend fun listCanvasPanels(
        baseUrl: String,
        credential: String,
        sessionId: String? = null,
    ): CanvasPanelsResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/canvas/panels"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            if (!sessionId.isNullOrBlank()) {
                parameter("session_id", sessionId)
            }
        }
        return decodeOrThrow(response)
    }

    suspend fun submitCanvasAction(
        baseUrl: String,
        credential: String,
        panelId: String,
        req: CanvasActionRequest,
    ): CanvasActionResponse {
        require('/' !in panelId && panelId.isNotBlank()) { "invalid panel_id" }
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/canvas/panels/$panelId/action"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(CanvasActionRequest.serializer(), req))
        }
        return decodeOrThrow(response)
    }

    suspend fun interactCanvasPanel(
        baseUrl: String,
        credential: String,
        panelId: String,
        req: CanvasInteractRequest,
        idempotencyKey: String? = null,
    ): CanvasInteractResponse {
        require('/' !in panelId && panelId.isNotBlank()) { "invalid panel_id" }
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/canvas/panels/$panelId/interact"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            if (!idempotencyKey.isNullOrBlank()) {
                header("Idempotency-Key", idempotencyKey)
            }
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(CanvasInteractRequest.serializer(), req))
        }
        return decodeOrThrow(response)
    }

    suspend fun dismissCanvasPanel(
        baseUrl: String,
        credential: String,
        panelId: String,
    ): CanvasPanel? {
        require('/' !in panelId && panelId.isNotBlank()) { "invalid panel_id" }
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/canvas/panels/$panelId"
        val response = httpClient.delete(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        return decodeOrThrow<CanvasPanelEnvelope>(response).panel
    }

    suspend fun listNodeTargets(
        baseUrl: String,
        credential: String,
    ): NodeTargetsResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/node/targets"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        return decodeOrThrow(response)
    }

    suspend fun approveNodeWorkspace(
        baseUrl: String,
        credential: String,
        deviceId: String,
        workspaceAlias: String,
    ): NodeWorkspaceApproveResponse {
        val safeDeviceId = requireSafePathSegment(deviceId, "device_id")
        val safeAlias = requireSafePathSegment(workspaceAlias, "workspace_alias")
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/node/$safeDeviceId/workspaces/$safeAlias/approve"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        return decodeOrThrow(response)
    }

    suspend fun disableNodeWorkspace(
        baseUrl: String,
        credential: String,
        deviceId: String,
        workspaceAlias: String,
    ): NodeWorkspaceDisableResponse {
        val safeDeviceId = requireSafePathSegment(deviceId, "device_id")
        val safeAlias = requireSafePathSegment(workspaceAlias, "workspace_alias")
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/node/$safeDeviceId/workspaces/$safeAlias/disable"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        return decodeOrThrow(response)
    }

    suspend fun panicNode(
        baseUrl: String,
        credential: String,
        deviceId: String,
    ): NodePanicResponse {
        val safeDeviceId = requireSafePathSegment(deviceId, "device_id")
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/node/$safeDeviceId/panic"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        return decodeOrThrow(response)
    }

    suspend fun resumeNode(
        baseUrl: String,
        credential: String,
        deviceId: String,
        request: NodeResumeRequest,
    ): NodeResumeResponse {
        val safeDeviceId = requireSafePathSegment(deviceId, "device_id")
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/node/$safeDeviceId/resume"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(NodeResumeRequest.serializer(), request))
        }
        return decodeOrThrow(response)
    }

    suspend fun getNodeCapabilities(
        baseUrl: String,
        credential: String,
        deviceId: String? = null,
    ): NodeCapabilitiesResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/node/capabilities"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            if (!deviceId.isNullOrBlank()) {
                parameter("device_id", deviceId)
            }
        }
        return decodeOrThrow(response)
    }

    suspend fun enableNodeCapability(
        baseUrl: String,
        credential: String,
        capabilityId: String,
        request: NodeCapabilityEnableRequest,
    ): NodeCapabilityEnableResponse {
        require('/' !in capabilityId && capabilityId.isNotBlank()) { "invalid capability_id" }
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/node/capabilities/$capabilityId/enable"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(NodeCapabilityEnableRequest.serializer(), request))
        }
        return decodeOrThrow(response)
    }

    suspend fun disableNodeCapability(
        baseUrl: String,
        credential: String,
        capabilityId: String,
        request: NodeCapabilityDisableRequest = NodeCapabilityDisableRequest(),
    ): NodeCapabilityDisableResponse {
        require('/' !in capabilityId && capabilityId.isNotBlank()) { "invalid capability_id" }
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/node/capabilities/$capabilityId/disable"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(NodeCapabilityDisableRequest.serializer(), request))
        }
        return decodeOrThrow(response)
    }

    suspend fun getNodeAudit(
        baseUrl: String,
        credential: String,
        deviceId: String? = null,
        capability: String? = null,
        limit: Int = 50,
    ): NodeAuditResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/node/audit"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            if (!deviceId.isNullOrBlank()) parameter("device_id", deviceId)
            if (!capability.isNullOrBlank()) parameter("capability", capability)
            parameter("limit", limit.coerceIn(1, 100))
        }
        return decodeOrThrow(response)
    }

    suspend fun uploadNodeArtifact(
        baseUrl: String,
        credential: String,
        intentId: String,
        commandId: String,
        mediaType: String,
        bytes: ByteArray,
    ): NodeArtifactUploadResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/node/artifacts"
        val response = httpClient.post(url) {
            timeout {
                requestTimeoutMillis = HTTP_UPLOAD_REQUEST_TIMEOUT_MS
                socketTimeoutMillis = HTTP_UPLOAD_REQUEST_TIMEOUT_MS
            }
            header(HttpHeaders.Authorization, "Bearer $credential")
            header("X-Aura-Intent-ID", intentId)
            header("X-Aura-Command-ID", commandId)
            contentType(ContentType.parse(mediaType))
            setBody(bytes)
        }
        return decodeOrThrow(response)
    }

    suspend fun postNodeEvents(
        baseUrl: String,
        credential: String,
        events: List<NodeEventFrame>,
    ): NodeEventBatchResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/node/events"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(NodeEventBatchRequest.serializer(), NodeEventBatchRequest(events)))
        }
        return decodeOrThrow(response)
    }

    suspend fun pauseReviewer(
        baseUrl: String,
        credential: String,
    ): ReviewerPauseResult {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/reviewer/pause"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        return decodeOrThrow(response)
    }

    suspend fun createReviewerResumeChallenge(
        baseUrl: String,
        credential: String,
    ): ReviewerResumeChallengeResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/reviewer/resume/challenge"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        return decodeOrThrow(response)
    }

    suspend fun resumeReviewer(
        baseUrl: String,
        credential: String,
        request: ReviewerResumeRequest,
    ): ReviewerPauseResult {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/reviewer/resume"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(ReviewerResumeRequest.serializer(), request))
        }
        return decodeOrThrow(response)
    }

    suspend fun undoReviewerRule(
        baseUrl: String,
        credential: String,
        ruleId: String,
        reason: String = "",
    ): ReviewerRuleUndoResult {
        require('/' !in ruleId && ruleId.isNotBlank()) { "invalid rule_id" }
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/reviewer/rules/$ruleId/undo"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(ReviewerRuleUndoRequest.serializer(), ReviewerRuleUndoRequest(reason)))
        }
        return decodeOrThrow(response)
    }

    suspend fun listActivityRuns(
        baseUrl: String,
        credential: String,
        sessionId: String? = null,
        kind: String = "all",
        includeTerminal: Boolean = true,
        limit: Int = 50,
    ): ActivityRunsResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/activity/runs"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            if (!sessionId.isNullOrBlank()) parameter("session_id", sessionId)
            parameter("kind", kind)
            parameter("include_terminal", includeTerminal)
            parameter("limit", limit.coerceIn(1, 100))
        }
        return decodeOrThrow(response)
    }

    suspend fun getActivityTrace(
        baseUrl: String,
        credential: String,
        kind: String,
        id: String,
        limit: Int = 50,
    ): ActivityTraceResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/activity/runs/$kind/$id/trace"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            parameter("limit", limit.coerceIn(1, 200))
        }
        return decodeOrThrow(response)
    }

    suspend fun listTeamGroups(
        baseUrl: String,
        credential: String,
        view: String? = null,
        sessionId: String? = null,
        limit: Int? = null,
    ): TeamGroupsResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/team/groups"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            if (!view.isNullOrBlank()) parameter("view", view)
            if (!sessionId.isNullOrBlank()) parameter("session_id", sessionId)
            if (limit != null && limit > 0) parameter("limit", limit.coerceIn(1, 100))
        }
        return decodeOrThrow(response)
    }

    suspend fun getTeamGroup(
        baseUrl: String,
        credential: String,
        groupId: String,
    ): TeamGroup {
        val cleanId = groupId.trim()
        require(cleanId.isNotEmpty() && '/' !in cleanId) { "invalid group_id" }
        val encodedId = cleanId.encodeURLPathPart()
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/team/groups/$encodedId"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        return decodeOrThrow(response)
    }

    suspend fun getTeamTaskDetail(
        baseUrl: String,
        credential: String,
        childId: String,
        limit: Int = 50,
    ): TeamTaskDetailResponse {
        val cleanId = childId.trim()
        require(cleanId.isNotEmpty() && '/' !in cleanId) { "invalid child_id" }
        val encodedId = cleanId.encodeURLPathPart()
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/team/tasks/$encodedId"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            if (limit > 0) parameter("limit", limit.coerceIn(1, 200))
        }
        return decodeOrThrow(response)
    }

    suspend fun getMemoryAboutTimezone(
        baseUrl: String,
        credential: String,
    ): String {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/memory?limit=1"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        val decoded: MemoryAboutTimezoneResponse = decodeOrThrow(response)
        return decoded.about?.timezone?.trim().orEmpty()
    }

    suspend fun getSetupStatus(baseUrl: String): SetupStatusResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/setup/status"
        val response = httpClient.get(url)
        return decodeOrThrow(response)
    }

    suspend fun claimSetup(baseUrl: String, request: SetupClaimRequest): SetupClaimResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/setup/claim"
        val response = httpClient.post(url) {
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(SetupClaimRequest.serializer(), request))
        }
        return decodeOrThrow(response)
    }

    suspend fun getSetupProgress(
        baseUrl: String,
        credential: String,
    ): SetupProgressResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/setup/progress"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        return decodeOrThrow(response)
    }

    suspend fun getAiLocal(
        baseUrl: String,
        credential: String,
    ): AiLocalResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/ai/local"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        return decodeOrThrow(response)
    }

    suspend fun checkAi(
        baseUrl: String,
        credential: String,
        request: AiCheckRequest,
        timeoutMs: Long = HTTP_AI_CHECK_TIMEOUT_MS,
    ): AiCheckResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/ai/check"
        val effectiveTimeoutMs = timeoutMs.coerceAtLeast(1_000L)
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            timeout {
                requestTimeoutMillis = effectiveTimeoutMs
                socketTimeoutMillis = effectiveTimeoutMs
            }
            setBody(AuraWireJson.encodeToString(AiCheckRequest.serializer(), request))
        }
        return decodeOrThrow(response)
    }

    suspend fun finishSetup(
        baseUrl: String,
        credential: String,
        request: SetupFinishRequest,
    ): SetupFinishResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/setup/finish"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(SetupFinishRequest.serializer(), request))
        }
        return decodeOrThrow(response)
    }

    suspend fun getConfigSchema(
        baseUrl: String,
        credential: String,
        ifNoneMatch: String? = null,
    ): ConfigSchemaFetchResult {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/config/schema"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            if (!ifNoneMatch.isNullOrBlank()) {
                header(HttpHeaders.IfNoneMatch, ifNoneMatch)
            }
        }
        if (response.status.value == 304) {
            return ConfigSchemaFetchResult.NotModified
        }
        if (!response.status.isSuccess()) {
            throwParsedError(response)
        }
        val etag = response.headers[HttpHeaders.ETag].orEmpty()
        val body = response.bodyAsText()
        val obj = AuraWireJson.decodeFromString(JsonObject.serializer(), body)
        return ConfigSchemaFetchResult.Updated(etag = etag, schema = obj)
    }

    suspend fun getConfig(
        baseUrl: String,
        credential: String,
        section: String? = null,
    ): ConfigDocumentResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/config"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            if (!section.isNullOrBlank()) {
                parameter("section", section)
            }
        }
        return decodeOrThrow(response)
    }

    suspend fun validateConfig(
        baseUrl: String,
        credential: String,
        request: ConfigValidateRequest,
    ): ConfigPatchPlan {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/config/validate"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(ConfigValidateRequest.serializer(), request))
        }
        return decodeOrThrow(response)
    }

    suspend fun createConfigChallenge(
        baseUrl: String,
        credential: String,
        request: ConfigChallengeRequest,
    ): ConfigChallengeResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/config/challenge"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(ConfigChallengeRequest.serializer(), request))
        }
        return decodeOrThrow(response)
    }

    suspend fun applyConfig(
        baseUrl: String,
        credential: String,
        request: ConfigApplyRequest,
    ): ConfigApplyResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/config/apply"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(ConfigApplyRequest.serializer(), request))
        }
        return decodeOrThrow(response)
    }

    suspend fun listConfigRevisions(
        baseUrl: String,
        credential: String,
        limit: Int = 50,
        before: Long = 0,
    ): ConfigRevisionsResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/config/revisions"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            parameter("limit", limit.coerceIn(1, 200))
            if (before > 0) {
                parameter("before", before)
            }
        }
        return decodeOrThrow(response)
    }

    suspend fun rollbackConfig(
        baseUrl: String,
        credential: String,
        request: ConfigRollbackRequest,
    ): ConfigApplyResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/config/rollback"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(ConfigRollbackRequest.serializer(), request))
        }
        return decodeOrThrow(response)
    }

    suspend fun exportConfigYaml(
        baseUrl: String,
        credential: String,
    ): Pair<String, Long> {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/config/export"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        if (!response.status.isSuccess()) {
            throwParsedError(response)
        }
        val rev = response.headers["X-Aura-Config-Revision"]?.toLongOrNull() ?: 0L
        return response.bodyAsText() to rev
    }

    suspend fun importConfigYaml(
        baseUrl: String,
        credential: String,
        request: ConfigImportRequest,
    ): ConfigApplyResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/config/import"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(ConfigImportRequest.serializer(), request))
        }
        return decodeOrThrow(response)
    }

    suspend fun listVaultSecrets(
        baseUrl: String,
        credential: String,
    ): VaultSecretsResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/secrets"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        return decodeOrThrow(response)
    }

    suspend fun putVaultSecret(
        baseUrl: String,
        credential: String,
        request: SecretWriteRequest,
    ): VaultSecretMeta {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/secrets"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(SecretWriteRequest.serializer(), request))
        }
        return decodeOrThrow(response)
    }

    suspend fun deleteVaultSecret(
        baseUrl: String,
        credential: String,
        name: String,
        request: SecretDeleteRequest,
    ): SecretDeleteResponse {
        require(name.isNotBlank() && '/' !in name) { "invalid secret name" }
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/secrets/$name"
        val response = httpClient.delete(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(SecretDeleteRequest.serializer(), request))
        }
        return decodeOrThrow(response)
    }

    suspend fun testConfigConnection(
        baseUrl: String,
        credential: String,
        request: TestConnectionRequest,
    ): TestConnectionResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/config/test-connection"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(TestConnectionRequest.serializer(), request))
        }
        return decodeOrThrow(response)
    }

    suspend fun discoverModels(
        baseUrl: String,
        credential: String,
        request: DiscoverModelsRequest,
    ): DiscoverModelsResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/config/discover-models"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(DiscoverModelsRequest.serializer(), request))
        }
        return decodeOrThrow(response)
    }

    suspend fun listLegacySecrets(
        baseUrl: String,
        credential: String,
    ): LegacySecretsResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/secrets/legacy"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        return decodeOrThrow(response)
    }

    suspend fun migrateLegacySecrets(
        baseUrl: String,
        credential: String,
        request: SecretMigrateRequest,
    ): SecretMigrateResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/secrets/migrate"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(SecretMigrateRequest.serializer(), request))
        }
        return decodeOrThrow(response)
    }

    suspend fun reportClientErrors(
        baseUrl: String,
        credential: String,
        request: ClientErrorIntakeRequest,
    ): ClientErrorIntakeResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/diagnostics/client-errors"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(ClientErrorIntakeRequest.serializer(), request))
        }
        return decodeOrThrow(response)
    }

    suspend fun listClientErrors(
        baseUrl: String,
        credential: String,
        status: String? = null,
        platform: String? = null,
        severity: String? = null,
        limit: Int = 50,
        cursor: String? = null,
    ): ClientErrorListResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/diagnostics/client-errors"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            if (!status.isNullOrBlank()) parameter("status", status)
            if (!platform.isNullOrBlank() && platform != "all") parameter("platform", platform)
            if (!severity.isNullOrBlank() && severity != "all") parameter("severity", severity)
            parameter("limit", limit.coerceIn(1, 200))
            if (!cursor.isNullOrBlank()) parameter("cursor", cursor)
        }
        return decodeOrThrow(response)
    }

    suspend fun getClientErrorDetail(
        baseUrl: String,
        credential: String,
        groupId: String,
    ): ClientErrorDetailResponse {
        val safeId = requireSafePathSegment(groupId, "group_id")
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/diagnostics/client-errors/$safeId"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        return decodeOrThrow(response)
    }

    suspend fun updateClientErrorStatus(
        baseUrl: String,
        credential: String,
        groupId: String,
        status: String,
    ): ClientErrorStatusUpdateResponse {
        val safeId = requireSafePathSegment(groupId, "group_id")
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/diagnostics/client-errors/$safeId"
        val response = httpClient.patch(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(ClientErrorStatusUpdateRequest.serializer(), ClientErrorStatusUpdateRequest(status)))
        }
        return decodeOrThrow(response)
    }

    suspend fun promoteClientErrorToLimitation(
        baseUrl: String,
        credential: String,
        groupId: String,
        note: String? = null,
    ): ClientErrorPromoteResponse {
        val safeId = requireSafePathSegment(groupId, "group_id")
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/diagnostics/client-errors/$safeId/promote-limitation"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(ClientErrorPromoteRequest.serializer(), ClientErrorPromoteRequest(note)))
        }
        return decodeOrThrow(response)
    }

    suspend fun deleteClientError(
        baseUrl: String,
        credential: String,
        groupId: String,
    ): ClientErrorDeleteResponse {
        val safeId = requireSafePathSegment(groupId, "group_id")
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/diagnostics/client-errors/$safeId"
        val response = httpClient.delete(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        return decodeOrThrow(response)
    }

    suspend fun requestSystemRestart(
        baseUrl: String,
        credential: String,
        request: SystemRestartRequest,
    ): SystemRestartResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/system/restart"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(SystemRestartRequest.serializer(), request))
        }
        return decodeOrThrow(response)
    }

    suspend fun inspectWebQrLogin(
        baseUrl: String,
        credential: String,
        loginId: String,
    ): WebQrLoginInspectResponse {
        val safeId = requireSafePathSegment(loginId, "login_id")
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/web/qr-login/$safeId/inspect"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        return decodeOrThrow(response)
    }

    suspend fun approveWebQrLogin(
        baseUrl: String,
        credential: String,
        loginId: String,
        request: WebQrLoginApproveRequest,
    ): WebQrLoginInspectResponse {
        val safeId = requireSafePathSegment(loginId, "login_id")
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/web/qr-login/$safeId/approve"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(WebQrLoginApproveRequest.serializer(), request))
        }
        return decodeOrThrow(response)
    }

    suspend fun rejectWebQrLogin(
        baseUrl: String,
        credential: String,
        loginId: String,
    ): WebQrLoginStateResponse {
        val safeId = requireSafePathSegment(loginId, "login_id")
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/web/qr-login/$safeId/reject"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        return decodeOrThrow(response)
    }

    suspend fun listWebSessions(
        baseUrl: String,
        credential: String,
    ): WebSessionsListResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/web/sessions"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        return decodeOrThrow(response)
    }

    suspend fun revokeWebSession(
        baseUrl: String,
        credential: String,
        sessionId: String,
    ): WebSessionRevokeResponse {
        val safeId = requireSafePathSegment(sessionId, "session_id")
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/web/sessions/$safeId"
        val response = httpClient.delete(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        return decodeOrThrow(response)
    }

    suspend fun listDesktopNodes(
        baseUrl: String,
        credential: String,
    ): DesktopNodesResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/desktop/nodes"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        return decodeOrThrow(response)
    }

    suspend fun listDesktopSessions(
        baseUrl: String,
        credential: String,
    ): DesktopSessionsResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/desktop/sessions"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        return decodeOrThrow(response)
    }

    suspend fun setDesktopSessionMode(
        baseUrl: String,
        credential: String,
        sessionId: String,
        mode: String,
    ): DesktopSessionModeResponse {
        val safeId = requireSafePathSegment(sessionId, "session_id")
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/desktop/sessions/$safeId/mode"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(DesktopSessionModeRequest.serializer(), DesktopSessionModeRequest(mode)))
        }
        if (!response.status.isSuccess()) {
            throwParsedError(response)
        }
        val body = response.bodyAsText().trim()
        if (body.isEmpty()) {
            return DesktopSessionModeResponse(sessionId = sessionId, mode = mode)
        }
        return runCatching {
            AuraWireJson.decodeFromString(DesktopSessionModeResponse.serializer(), body)
        }.getOrElse {
            DesktopSessionModeResponse(sessionId = sessionId, mode = mode)
        }
    }

    suspend fun pauseDesktopSession(
        baseUrl: String,
        credential: String,
        sessionId: String,
    ) {
        val safeId = requireSafePathSegment(sessionId, "session_id")
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/desktop/sessions/$safeId/pause"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        if (!response.status.isSuccess()) {
            throwParsedError(response)
        }
    }

    suspend fun resumeDesktopSession(
        baseUrl: String,
        credential: String,
        sessionId: String,
    ) {
        val safeId = requireSafePathSegment(sessionId, "session_id")
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/desktop/sessions/$safeId/resume"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        if (!response.status.isSuccess()) {
            throwParsedError(response)
        }
    }

    suspend fun abortDesktopSession(
        baseUrl: String,
        credential: String,
        sessionId: String,
    ) {
        val safeId = requireSafePathSegment(sessionId, "session_id")
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/desktop/sessions/$safeId/abort"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        if (!response.status.isSuccess()) {
            throwParsedError(response)
        }
    }

    suspend fun compileDesktopSkill(
        baseUrl: String,
        credential: String,
        sessionId: String,
        request: DesktopCompileSkillRequest,
    ): DesktopCompileSkillResponse {
        val safeId = requireSafePathSegment(sessionId, "session_id")
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/desktop/sessions/$safeId/compile-skill"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(DesktopCompileSkillRequest.serializer(), request))
        }
        return decodeOrThrow(response)
    }

    suspend fun panicAllDesktopSessions(
        baseUrl: String,
        credential: String,
    ): DesktopPanicAllResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/desktop/panic"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        return decodeOrThrow(response)
    }

    suspend fun revokeAllWebSessions(
        baseUrl: String,
        credential: String,
    ): WebSessionsRevokeAllResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/web/sessions"
        val response = httpClient.delete(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        return decodeOrThrow(response)
    }

    suspend fun getSystemCapabilities(
        baseUrl: String,
        credential: String,
    ): SystemCapabilitiesResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/system/capabilities"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        return decodeOrThrow(response)
    }

    suspend fun checkServerUpdate(
        baseUrl: String,
        credential: String,
        refresh: Boolean = false,
        channel: String? = null,
    ): SystemUpdateCheckResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/system/update/check"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            if (refresh) {
                parameter("refresh", "true")
            }
            if (!channel.isNullOrBlank()) {
                parameter("channel", channel)
            }
        }
        return decodeOrThrow(response)
    }

    suspend fun createServerUpdateChallenge(
        baseUrl: String,
        credential: String,
        request: SystemUpdateChallengeRequest,
    ): SystemUpdateChallengeResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/system/update/challenge"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(SystemUpdateChallengeRequest.serializer(), request))
        }
        return decodeOrThrow(response)
    }

    suspend fun applyServerUpdate(
        baseUrl: String,
        credential: String,
        request: SystemUpdateApplyRequest,
        idempotencyKey: String,
    ): SystemUpdateJobAcceptedResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/system/update/apply"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            header("Idempotency-Key", idempotencyKey)
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(SystemUpdateApplyRequest.serializer(), request))
        }
        return decodeOrThrow(response)
    }

    suspend fun getServerUpdateStatus(
        baseUrl: String,
        credential: String,
    ): SystemUpdateStatusResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/system/update/status"
        val response = httpClient.get(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
        }
        return decodeOrThrow(response)
    }

    suspend fun rollbackServerUpdate(
        baseUrl: String,
        credential: String,
        request: SystemUpdateRollbackRequest,
        idempotencyKey: String,
    ): SystemUpdateJobAcceptedResponse {
        val url = "${CanonicalBaseUrl.normalize(baseUrl)}/v1/app/system/update/rollback"
        val response = httpClient.post(url) {
            header(HttpHeaders.Authorization, "Bearer $credential")
            header("Idempotency-Key", idempotencyKey)
            contentType(ContentType.Application.Json)
            setBody(AuraWireJson.encodeToString(SystemUpdateRollbackRequest.serializer(), request))
        }
        return decodeOrThrow(response)
    }

    private fun requireSafePathSegment(raw: String, label: String): String {
        require(raw.isNotEmpty() && raw.length <= 128) { "invalid $label" }
        require(raw != "." && raw != "..") { "invalid $label" }
        for (ch in raw) {
            require(
                ch.code > 0x20 &&
                    ch.code != 0x7F &&
                    ch != '/' &&
                    ch != '\\' &&
                    ch != '?' &&
                    ch != '#' &&
                    ch != '%',
            ) { "invalid $label" }
        }
        return raw.encodeURLPathPart()
    }

    private fun encodeSafeSessionPath(raw: String): String {
        require(raw.isNotEmpty() && raw.length <= 256) { "invalid session_id" }
        for (ch in raw) {
            require(
                ch.code > 0x20 &&
                    ch.code != 0x7F &&
                    ch != '\\' &&
                    ch != '?' &&
                    ch != '#' &&
                    ch != '%',
            ) { "invalid session_id" }
        }
        val segments = raw.split('/')
        require(segments.isNotEmpty() && segments.all { it.isNotEmpty() && it != "." && it != ".." }) {
            "invalid session_id"
        }
        return segments.joinToString("/") { it.encodeURLPathPart() }
    }

    private suspend inline fun <reified T> decodeOrThrow(response: HttpResponse): T {
        if (!response.status.isSuccess()) {
            throwParsedError(response)
        }
        val body = response.bodyAsText()
        return AuraWireJson.decodeFromString(body)
    }

    private suspend fun throwParsedError(response: HttpResponse): Nothing {
        val status = response.status.value
        val raw = runCatching { response.bodyAsText() }.getOrDefault("")
        if (status == 426) {
            val upgrade = runCatching {
                AuraWireJson.decodeFromString<ClientUpgradeRequiredEnvelope>(raw)
            }.getOrNull()
            val msg = upgrade?.error?.message?.ifBlank { null }
                ?: raw.ifBlank { "Please update Aura Mobile to connect to this server." }
            val ex = ClientUpgradeRequiredException(
                minVersion = upgrade?.minVersion.orEmpty(),
                currentVersion = upgrade?.currentVersion?.ifBlank { clientVersion } ?: clientVersion,
                platform = upgrade?.platform?.ifBlank { clientPlatform } ?: clientPlatform,
                downloadUrl = upgrade?.downloadUrl.orEmpty(),
                message = msg,
            )
            runCatching { onClientUpgradeRequired?.invoke(ex) }
            throw ex
        }
        val parsed = runCatching {
            AuraWireJson.decodeFromString<ApiErrorEnvelope>(raw)
        }.getOrNull()
        val code = parsed?.error?.code ?: "http_$status"
        val msg = parsed?.error?.message ?: raw.ifBlank { "HTTP $status" }
        val file = parsed?.file?.trim()?.ifBlank { null }
        val ex = AppApiException(statusCode = status, errorCode = code, message = msg, file = file)
        val reqPath = runCatching { response.call.request.url.encodedPath }.getOrDefault("")
        if (status >= 500 && !reqPath.contains("/diagnostics/client-errors")) {
            runCatching { onUnexpectedError?.invoke(status, code, reqPath, msg) }
        }
        if (ex.isRevokedOrExpired) {
            onDeviceRevoked()
        }
        throw ex
    }
}
