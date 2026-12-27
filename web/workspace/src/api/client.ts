import type {
  AICheckRequest,
  AICheckResponse,
  AILocalResponse,
  ActiveWebSessionItem,
  ActivityRunsResponse,
  ActivityTraceResponse,
  AddFolderInput,
  ApprovalCard,
  ApprovalChallengeResponse,
  ApprovalResolveAction,
  AttachmentUploadResponse,
  CanvasActionInput,
  CanvasInteractInput,
  CanvasInteractResponse,
  CanvasPanel,
  ClarificationItem,
  ClientErrorDetailResponse,
  ClientErrorGroupView,
  ClientErrorIntakeResponse,
  ClientErrorReport,
  ClientErrorsListResponse,
  ClientErrorStatus,
  CommandCatalogResponse,
  ConfigApplyResponse,
  ConfigChallengeResponse,
  ConfigDocumentResponse,
  ConfigRevision,
  CreateProjectInput,
  DeliveryMode,
  AstralGrounderProbeRequest,
  AstralGrounderProbeResponse,
  AstralProfileResponse,
  DesktopPolicyPendingResponse,
  DesktopPolicyUpdateRequest,
  DesktopSessionModeResponse,
  DiscoverModelsRequest,
  DiscoverModelsResponse,
  IdentityProofResponse,
  InboxEffectChallengeResponse,
  InboxEffectMarkResponse,
  InboxItemResponse,
  InboxListResponse,
  InboxView,
  JsonSchemaNode,
  LegacySecretsResponse,
  ListProjectsResponse,
  ListWebSessionsResponse,
  NodeTarget,
  OperationChallenge,
  OperationExecuteResponse,
  OperationPreviewResponse,
  PairCodeRequest,
  PairCodeResponse,
  PairRedeemResponse,
  PairStatusResponse,
  PatchPlan,
  PersonaCapabilitiesCatalog,
  PersonaSummary,
  PluginOAuthCompleteResponse,
  PluginOAuthStartResponse,
  PluginsCatalogResponse,
  AppConnectRequest,
  AppConnectResponse,
  AppsListResponse,
  ProjectFolderView,
  ProjectView,
  PushTestResponse,
  RelayCheckAddressResponse,
  RelayDisconnectResponse,
  RelayEnableRequest,
  RelayReconnectResponse,
  RelayStatusResponse,
  RevokeAllWebSessionsResponse,
  RevokeWebSessionResponse,
  SecretMeta,
  SecretMigrateRequest,
  SecretMigrateResponse,
  SendMessageRequest,
  SendMessageResponse,
  SessionEventsPage,
  SessionListItem,
  SessionPatchResponse,
  SetupClaimResponse,
  SetupFinishRequest,
  SetupFinishResponse,
  SetupProgressResponse,
  SetupStatusResponse,
  StationGrantChallengeRequest,
  StationGrantChallengeResponse,
  SystemCapabilitiesResponse,
  SystemUpdateApplyRequest,
  SystemUpdateChallengeRequest,
  SystemUpdateChallengeResponse,
  SystemUpdateCheckResponse,
  SystemUpdateJobAcceptedResponse,
  SystemUpdateRollbackRequest,
  SystemUpdateStatusResponse,
  TeamGroup,
  TeamGroupsResponse,
  TeamGroupsView,
  TeamTaskDetailResponse,
  TestConnectionResponse,
  UnlockProof,
  UpdateFolderInput,
  UpdateProjectInput,
  ValidatePathResponse,
  WebAuthLoginBeginResponse,
  WebAuthnAssertion,
  WebAuthnCreationOptions,
  WebAuthnCredentialInfo,
  WebBrowserLoginChallengeResponse,
  WebBrowserLoginStartResponse,
  WebCliLoginRedeemResponse,
  WebDraftKeyResponse,
  WebLoginOptionsResponse,
  WebMeResponse,
  WebQrLoginCancelResponse,
  WebQrLoginStartResponse,
  WebQrLoginStatusResponse,
  WebSessionResponse,
  WorkspaceCheckpoint,
  WorkspaceDiffResponse,
  WorkspaceFileResponse,
  WorkspaceTreeResponse,
} from './types';
import {
  parseAICheckResponse,
  parseAILocalResponse,
  parseSetupFinishResponse,
  parseSetupProgressResponse,
} from './setupParsers';
import {
  parsePairCodeResponse,
  parsePushTestResponse,
  parseRelayCheckAddressResponse,
  parseRelayStatusResponse,
} from './relayParsers';
import {
  AuraApiError,
  createRuntimeBridge,
  type RuntimeBridge,
  type ServerVersionDriftEvent,
} from '../platform/bridge';
import { generateIdempotencyKey, sha256Hex } from '../platform/crypto';
import { attachTelemetryClient, reportApiFailure } from '../platform/telemetry';

export { AuraApiError };
export const DEFAULT_WEB_CAPABILITIES = ['chat', 'approvals', 'canvas', 'voice', 'config_admin'] as const;

export class AuraWorkspaceClient {
  readonly bridge: RuntimeBridge;
  private cachedSchema: JsonSchemaNode | null = null;
  private cachedSchemaETag: string | null = null;
  private cachedCommands: CommandCatalogResponse | null = null;
  private cachedCommandsETag: string | null = null;

  constructor(bridge?: RuntimeBridge) {
    this.bridge = bridge || createRuntimeBridge();
  }

  onServerVersionDrift(listener: (event: ServerVersionDriftEvent) => void): () => void {
    if (this.bridge.onServerVersionDrift) {
      return this.bridge.onServerVersionDrift(listener);
    }
    return () => undefined;
  }

  async getMe(): Promise<WebMeResponse> {
    const me = await this.bridge.request<WebMeResponse>('/v1/app/web/me', { method: 'GET' });
    if (me.csrf_token) {
      this.bridge.setCsrfToken(me.csrf_token);
    }
    return me;
  }

  async getWebLoginOptions(): Promise<WebLoginOptionsResponse> {
    return this.bridge.request<WebLoginOptionsResponse>('/v1/app/web/login-options', {
      method: 'GET',
    });
  }

  async getWebDraftKey(): Promise<WebDraftKeyResponse> {
    return this.bridge.request<WebDraftKeyResponse>('/v1/app/web/draft-key', {
      method: 'GET',
    });
  }

  async exchangeWebSession(oneTimeBearer: string, stay?: boolean): Promise<WebSessionResponse> {
    const res = await this.bridge.request<WebSessionResponse>('/v1/app/web/session', {
      method: 'POST',
      oneTimeBearer,
      ...(typeof stay === 'boolean' ? { body: JSON.stringify({ stay }) } : {}),
    });
    if (res.csrf_token) {
      this.bridge.setCsrfToken(res.csrf_token);
    }
    return res;
  }

  async beginPasskeyLogin(deviceId?: string): Promise<WebAuthLoginBeginResponse> {
    return this.bridge.request<WebAuthLoginBeginResponse>('/v1/app/web/auth/login/begin', {
      method: 'POST',
      body: JSON.stringify(deviceId ? { device_id: deviceId } : {}),
    });
  }

  async finishPasskeyLogin(
    assertion: WebAuthnAssertion,
    challenge?: string,
    stay?: boolean,
  ): Promise<WebSessionResponse> {
    const res = await this.bridge.request<WebSessionResponse>('/v1/app/web/auth/login/finish', {
      method: 'POST',
      body: JSON.stringify({
        ...(challenge ? { challenge } : {}),
        credential_id: assertion.credential_id,
        client_data_json: assertion.client_data_json,
        authenticator_data: assertion.authenticator_data,
        signature: assertion.signature,
        ...(assertion.user_handle ? { user_handle: assertion.user_handle } : {}),
        ...(typeof stay === 'boolean' ? { stay } : {}),
      }),
    });
    if (res.csrf_token) {
      this.bridge.setCsrfToken(res.csrf_token);
    }
    return res;
  }

  async logout(): Promise<void> {
    try {
      if (this.bridge.mode === 'tauri') {
        await this.bridge.disconnectProfile?.({ clearCredentials: false });
        return;
      }
      await this.bridge.request('/v1/app/web/logout', { method: 'POST' });
    } finally {
      this.bridge.setCsrfToken(null);
      attachTelemetryClient(null);
    }
  }

  async startWebQrLogin(stay?: boolean): Promise<WebQrLoginStartResponse> {
    return this.bridge.request<WebQrLoginStartResponse>('/v1/app/web/qr-login/start', {
      method: 'POST',
      ...(typeof stay === 'boolean' ? { body: JSON.stringify({ stay }) } : {}),
    });
  }

  async pollWebQrLoginStatus(loginId: string, pollToken: string): Promise<WebQrLoginStatusResponse> {
    const res = await this.bridge.request<WebQrLoginStatusResponse>(
      `/v1/app/web/qr-login/${encodeURIComponent(loginId)}/status`,
      {
        method: 'GET',
        oneTimeBearer: pollToken,
      },
    );
    if (res.session?.csrf_token) {
      this.bridge.setCsrfToken(res.session.csrf_token);
    }
    return res;
  }

  async cancelWebQrLogin(
    loginId: string,
    pollToken: string,
    options?: { keepalive?: boolean },
  ): Promise<WebQrLoginCancelResponse> {
    return this.bridge.request<WebQrLoginCancelResponse>(
      `/v1/app/web/qr-login/${encodeURIComponent(loginId)}/cancel`,
      {
        method: 'POST',
        oneTimeBearer: pollToken,
        keepalive: options?.keepalive,
      },
    );
  }

  async redeemWebCliLogin(code: string, stay?: boolean): Promise<WebCliLoginRedeemResponse> {
    const raw = await this.bridge.request<WebCliLoginRedeemResponse & Partial<WebSessionResponse>>(
      '/v1/app/web/cli-login/redeem',
      {
        method: 'POST',
        body: JSON.stringify(typeof stay === 'boolean' ? { code, stay } : { code }),
      },
    );
    if (raw.kind === 'browser_pending') {
      return raw;
    }
    const session: WebSessionResponse | undefined =
      raw.session ||
      (raw.device_id && raw.csrf_token
        ? {
            session_id: raw.session_id,
            device_id: raw.device_id,
            owner_id: raw.owner_id || '',
            device_name: raw.device_name || '',
            platform: raw.platform || 'web',
            capabilities: raw.capabilities || [],
            csrf_token: raw.csrf_token,
            stay: raw.stay,
            expires_at: raw.expires_at || '',
            passkey_enrolled: raw.passkey_enrolled,
          }
        : undefined);
    if (session?.csrf_token) {
      this.bridge.setCsrfToken(session.csrf_token);
    }
    return {
      kind: raw.kind || 'cli_session',
      session,
    };
  }

  async challengeWebBrowserLogin(): Promise<WebBrowserLoginChallengeResponse> {
    return this.bridge.request<WebBrowserLoginChallengeResponse>('/v1/app/web/browser-login/challenge', {
      method: 'POST',
    });
  }

  async startWebBrowserLogin(
    challenge: string,
    unlockProof: UnlockProof,
  ): Promise<WebBrowserLoginStartResponse> {
    return this.bridge.request<WebBrowserLoginStartResponse>('/v1/app/web/browser-login/start', {
      method: 'POST',
      body: JSON.stringify({ challenge, unlock_proof: unlockProof }),
    });
  }

  async approveWebBrowserLogin(loginId: string, choice: string): Promise<WebQrLoginCancelResponse> {
    return this.bridge.request<WebQrLoginCancelResponse>(
      `/v1/app/web/browser-login/${encodeURIComponent(loginId)}/approve`,
      {
        method: 'POST',
        body: JSON.stringify({ choice }),
      },
    );
  }

  async rejectWebBrowserLogin(loginId: string): Promise<WebQrLoginCancelResponse> {
    return this.bridge.request<WebQrLoginCancelResponse>(
      `/v1/app/web/browser-login/${encodeURIComponent(loginId)}/reject`,
      {
        method: 'POST',
      },
    );
  }

  async listWebSessions(): Promise<ActiveWebSessionItem[]> {
    const res = await this.bridge.request<ListWebSessionsResponse>('/v1/app/web/sessions', {
      method: 'GET',
    });
    return res.sessions || [];
  }

  async revokeWebSession(sessionId: string): Promise<RevokeWebSessionResponse> {
    return this.bridge.request<RevokeWebSessionResponse>(
      `/v1/app/web/sessions/${encodeURIComponent(sessionId)}`,
      {
        method: 'DELETE',
      },
    );
  }

  async revokeOtherWebSessions(includeCurrent = false): Promise<RevokeAllWebSessionsResponse> {
    const q = includeCurrent ? '?include_current=true' : '';
    return this.bridge.request<RevokeAllWebSessionsResponse>(`/v1/app/web/sessions${q}`, {
      method: 'DELETE',
    });
  }

  async getIdentity(nonce: string): Promise<IdentityProofResponse> {
    return this.bridge.request<IdentityProofResponse>(`/v1/app/identity?nonce=${encodeURIComponent(nonce)}`, {
      method: 'GET',
    });
  }

  async issuePairCode(payload: PairCodeRequest): Promise<PairCodeResponse> {
    const raw = await this.bridge.request<unknown>('/v1/app/pair/code', {
      method: 'POST',
      body: JSON.stringify(payload),
    });
    return parsePairCodeResponse(raw);
  }

  async getRelayStatus(): Promise<RelayStatusResponse> {
    const raw = await this.bridge.request<unknown>('/v1/app/relay/status', {
      method: 'GET',
    });
    return parseRelayStatusResponse(raw);
  }

  async checkRelayAddress(address: string, signal?: AbortSignal): Promise<RelayCheckAddressResponse> {
    const raw = await this.bridge.request<unknown>('/v1/app/relay/check-address', {
      method: 'POST',
      body: JSON.stringify({ address }),
      signal,
    });
    return parseRelayCheckAddressResponse(raw);
  }

  async enableRelay(payload: RelayEnableRequest, signal?: AbortSignal): Promise<RelayStatusResponse> {
    const raw = await this.bridge.request<unknown>('/v1/app/relay/enable', {
      method: 'POST',
      body: JSON.stringify(payload),
      signal,
    });
    return parseRelayStatusResponse(raw);
  }

  async disconnectRelay(): Promise<RelayDisconnectResponse> {
    return this.bridge.request<RelayDisconnectResponse>('/v1/app/relay/disconnect', {
      method: 'POST',
    });
  }

  async reconnectRelay(): Promise<RelayReconnectResponse> {
    return this.bridge.request<RelayReconnectResponse>('/v1/app/relay/reconnect', {
      method: 'POST',
    });
  }

  async sendPushTest(deviceId: string): Promise<PushTestResponse> {
    const raw = await this.bridge.request<unknown>(
      `/v1/app/devices/${encodeURIComponent(deviceId)}/push/test`,
      { method: 'POST' },
    );
    return parsePushTestResponse(raw);
  }

  async clearDevicePush(deviceId: string): Promise<void> {
    await this.bridge.request<void>(
      `/v1/app/devices/${encodeURIComponent(deviceId)}/push`,
      { method: 'DELETE' },
    );
  }

  async redeemPairing(payload: {
    setup_code: string;
    device_name: string;
    platform: 'web';
    public_key_alg: string;
    public_key_b64: string;
    requested_capabilities: string[];
    match?: number;
  }): Promise<PairRedeemResponse> {
    return this.bridge.request<PairRedeemResponse>('/v1/app/pair/redeem', {
      method: 'POST',
      body: JSON.stringify(payload),
    });
  }

  async pollPairingStatus(requestId: string, pollToken: string): Promise<PairStatusResponse> {
    return this.bridge.request<PairStatusResponse>(`/v1/app/pair/status/${encodeURIComponent(requestId)}`, {
      method: 'GET',
      oneTimeBearer: pollToken,
    });
  }

  async cancelPairing(
    requestId: string,
    pollToken: string,
    options?: { keepalive?: boolean },
  ): Promise<PairStatusResponse> {
    return this.bridge.request<PairStatusResponse>(`/v1/app/pair/${encodeURIComponent(requestId)}/cancel`, {
      method: 'POST',
      oneTimeBearer: pollToken,
      keepalive: options?.keepalive,
    });
  }

  async getSetupStatus(): Promise<SetupStatusResponse> {
    return this.bridge.request<SetupStatusResponse>('/v1/app/setup/status', { method: 'GET' });
  }

  async claimSetup(payload: {
    setup_token: string;
    device_name: string;
    platform: 'web';
    public_key_alg: string;
    public_key_b64: string;
    requested_capabilities?: readonly string[];
  }): Promise<SetupClaimResponse> {
    return this.bridge.request<SetupClaimResponse>('/v1/app/setup/claim', {
      method: 'POST',
      body: JSON.stringify(payload),
    });
  }

  async getSetupProgress(signal?: AbortSignal): Promise<SetupProgressResponse> {
    const raw = await this.bridge.request<unknown>('/v1/app/setup/progress', {
      method: 'GET',
      signal,
    });
    return parseSetupProgressResponse(raw);
  }

  async getAILocal(signal?: AbortSignal): Promise<AILocalResponse> {
    const raw = await this.bridge.request<unknown>('/v1/app/ai/local', {
      method: 'GET',
      signal,
    });
    return parseAILocalResponse(raw);
  }

  async checkAI(
    payload: AICheckRequest,
    opts?: { signal?: AbortSignal; timeoutMs?: number },
  ): Promise<AICheckResponse> {
    const raw = await this.bridge.request<unknown>('/v1/app/ai/check', {
      method: 'POST',
      body: JSON.stringify(payload),
      signal: opts?.signal,
      timeoutMs: opts?.timeoutMs ?? 200_000,
    });
    return parseAICheckResponse(raw);
  }

  async finishSetup(
    payload: SetupFinishRequest,
    opts?: { signal?: AbortSignal },
  ): Promise<SetupFinishResponse> {
    const raw = await this.bridge.request<unknown>('/v1/app/setup/finish', {
      method: 'POST',
      body: JSON.stringify(payload),
      signal: opts?.signal,
    });
    return parseSetupFinishResponse(raw);
  }

  async listPersonas(): Promise<{ default_agent_id: string; personas: PersonaSummary[] }> {
    return this.bridge.request<{ default_agent_id: string; personas: PersonaSummary[] }>('/v1/app/personas', {
      method: 'GET',
    });
  }

  async getPersonaCapabilitiesCatalog(): Promise<PersonaCapabilitiesCatalog> {
    return this.bridge.request<PersonaCapabilitiesCatalog>('/v1/app/personas/capabilities-catalog', {
      method: 'GET',
    });
  }

  async getPluginsCatalog(): Promise<PluginsCatalogResponse> {
    return this.bridge.request<PluginsCatalogResponse>('/v1/app/plugins/catalog', {
      method: 'GET',
    });
  }

  async listApps(): Promise<AppsListResponse> {
    return this.bridge.request<AppsListResponse>('/v1/app/apps', {
      method: 'GET',
    });
  }

  async challengeAppConnect(digest: string): Promise<OperationChallenge> {
    return this.bridge.request<OperationChallenge>('/v1/app/operations/apps.connect/challenge', {
      method: 'POST',
      body: JSON.stringify({ request_digest: digest, preview_digest: digest }),
    });
  }

  async connectApp(payload: AppConnectRequest): Promise<AppConnectResponse> {
    return this.bridge.request<AppConnectResponse>('/v1/app/apps/connect', {
      method: 'POST',
      headers: { 'Idempotency-Key': generateIdempotencyKey('app_connect') },
      body: JSON.stringify(payload),
    });
  }

  async startPluginOAuth(pluginId: string, preferPaste = false): Promise<PluginOAuthStartResponse> {
    return this.bridge.request<PluginOAuthStartResponse>(
      `/v1/app/plugins/${encodeURIComponent(pluginId)}/oauth/start`,
      {
        method: 'POST',
        body: JSON.stringify(preferPaste ? { prefer_paste: true } : {}),
      },
    );
  }

  async completePluginOAuth(
    pluginId: string,
    payload: { state: string; callback_url: string },
  ): Promise<PluginOAuthCompleteResponse> {
    return this.bridge.request<PluginOAuthCompleteResponse>(
      `/v1/app/plugins/${encodeURIComponent(pluginId)}/oauth/complete`,
      {
        method: 'POST',
        body: JSON.stringify(payload),
      },
    );
  }

  async listProjects(includeArchived = false): Promise<ListProjectsResponse> {
    const q = includeArchived ? '?include_archived=1' : '?include_archived=0';
    const res = await this.bridge.request<ListProjectsResponse>(`/v1/app/projects${q}`, {
      method: 'GET',
    });
    return {
      projects: res.projects || [],
      general_session_count: res.general_session_count ?? 0,
    };
  }

  async validateProjectPath(rootPath: string, projectId?: string): Promise<ValidatePathResponse> {
    return this.bridge.request<ValidatePathResponse>('/v1/app/projects/validate-path', {
      method: 'POST',
      body: JSON.stringify({
        root_path: rootPath,
        ...(projectId ? { project_id: projectId } : {}),
      }),
    });
  }

  async requestStationGrantChallenge(
    input: StationGrantChallengeRequest,
  ): Promise<StationGrantChallengeResponse> {
    return this.bridge.request<StationGrantChallengeResponse>('/v1/app/projects/station-grant-challenge', {
      method: 'POST',
      body: JSON.stringify(input),
    });
  }

  async createProject(input: CreateProjectInput): Promise<{ project: ProjectView }> {
    return this.bridge.request<{ project: ProjectView }>('/v1/app/projects', {
      method: 'POST',
      body: JSON.stringify(input),
    });
  }

  async updateProject(projectId: string, input: UpdateProjectInput): Promise<{ project: ProjectView }> {
    return this.bridge.request<{ project: ProjectView }>(
      `/v1/app/projects/${encodeURIComponent(projectId)}`,
      {
        method: 'PATCH',
        body: JSON.stringify(input),
      },
    );
  }

  async archiveProject(projectId: string, archived: boolean): Promise<{ project: ProjectView }> {
    return this.bridge.request<{ project: ProjectView }>(
      `/v1/app/projects/${encodeURIComponent(projectId)}/archive`,
      {
        method: 'POST',
        body: JSON.stringify({ archived }),
      },
    );
  }

  async deleteProject(projectId: string): Promise<{ deleted: boolean; detached_sessions: number }> {
    return this.bridge.request<{ deleted: boolean; detached_sessions: number }>(
      `/v1/app/projects/${encodeURIComponent(projectId)}`,
      { method: 'DELETE' },
    );
  }

  async addProjectFolder(
    projectId: string,
    input: AddFolderInput,
  ): Promise<{ project: ProjectView; folder: ProjectFolderView }> {
    return this.bridge.request<{ project: ProjectView; folder: ProjectFolderView }>(
      `/v1/app/projects/${encodeURIComponent(projectId)}/folders`,
      {
        method: 'POST',
        body: JSON.stringify(input),
      },
    );
  }

  async updateProjectFolder(
    projectId: string,
    folderId: string,
    input: UpdateFolderInput,
  ): Promise<{ project: ProjectView; folder: ProjectFolderView }> {
    return this.bridge.request<{ project: ProjectView; folder: ProjectFolderView }>(
      `/v1/app/projects/${encodeURIComponent(projectId)}/folders/${encodeURIComponent(folderId)}`,
      {
        method: 'PATCH',
        body: JSON.stringify(input),
      },
    );
  }

  async deleteProjectFolder(projectId: string, folderId: string): Promise<{ project: ProjectView }> {
    return this.bridge.request<{ project: ProjectView }>(
      `/v1/app/projects/${encodeURIComponent(projectId)}/folders/${encodeURIComponent(folderId)}`,
      { method: 'DELETE' },
    );
  }

  async createSession(input?: {
    project_id?: string;
    agent_id?: string;
    title?: string;
  }): Promise<{ session: SessionListItem }> {
    return this.bridge.request<{ session: SessionListItem }>('/v1/app/sessions', {
      method: 'POST',
      body: JSON.stringify(input || {}),
    });
  }

  async listSessions(params?: {
    agentId?: string;
    projectId?: string;
    cursor?: string;
    limit?: number;
  }): Promise<{ sessions: SessionListItem[]; next_cursor?: string; has_more: boolean }> {
    const q = new URLSearchParams();
    if (params?.agentId) q.set('agent_id', params.agentId);
    if (params?.projectId) q.set('project_id', params.projectId);
    if (params?.cursor) q.set('cursor', params.cursor);
    if (params?.limit) q.set('limit', String(params.limit));
    const qs = q.toString();
    return this.bridge.request(`/v1/app/sessions${qs ? `?${qs}` : ''}`, { method: 'GET' });
  }

  async listSessionEvents(
    sessionId: string,
    params?: { afterSeq?: number; beforeSeq?: number; tail?: boolean; limit?: number },
  ): Promise<SessionEventsPage> {
    const q = new URLSearchParams();
    if (params?.afterSeq !== undefined) q.set('after_seq', String(params.afterSeq));
    if (params?.beforeSeq !== undefined) q.set('before_seq', String(params.beforeSeq));
    if (params?.tail) q.set('tail', 'true');
    if (params?.limit) q.set('limit', String(params.limit));
    const qs = q.toString();
    return this.bridge.request<SessionEventsPage>(
      `/v1/app/sessions/${encodeURIComponent(sessionId)}/events${qs ? `?${qs}` : ''}`,
      { method: 'GET' },
    );
  }

  async sendMessage(
    sessionId: string,
    payload: SendMessageRequest,
    idempotencyKey?: string,
  ): Promise<SendMessageResponse> {
    return this.bridge.request<SendMessageResponse>(
      `/v1/app/sessions/${encodeURIComponent(sessionId)}/messages`,
      {
        method: 'POST',
        headers: { 'Idempotency-Key': idempotencyKey || generateIdempotencyKey('msg') },
        body: JSON.stringify(payload),
      },
    );
  }

  async cancelSession(sessionId: string): Promise<{ session_id: string; cancelled: boolean }> {
    return this.bridge.request(`/v1/app/sessions/${encodeURIComponent(sessionId)}/cancel`, {
      method: 'POST',
    });
  }

  async setSessionTitle(sessionId: string, title: string): Promise<{ session_id: string; title: string }> {
    return this.bridge.request(`/v1/app/sessions/${encodeURIComponent(sessionId)}/title`, {
      method: 'PATCH',
      body: JSON.stringify({ title }),
    });
  }

  async setSessionMode(
    sessionId: string,
    mode: DeliveryMode | 'default',
  ): Promise<{ session_id: string; effective_mode: DeliveryMode }> {
    return this.bridge.request(`/v1/app/sessions/${encodeURIComponent(sessionId)}/mode`, {
      method: 'PATCH',
      body: JSON.stringify({ mode }),
    });
  }

  async updateSessionProject(
    sessionId: string,
    projectId: string | null,
  ): Promise<SessionPatchResponse> {
    return this.bridge.request(`/v1/app/sessions/${encodeURIComponent(sessionId)}`, {
      method: 'PATCH',
      body: JSON.stringify({ project_id: projectId }),
    });
  }

  async updateSessionSecurity(
    sessionId: string,
    patch: {
      approval_mode?: string | null;
      sandbox_mode?: string | null;
      sandbox_ttl?: string;
    },
  ): Promise<SessionPatchResponse> {
    return this.bridge.request(`/v1/app/sessions/${encodeURIComponent(sessionId)}`, {
      method: 'PATCH',
      body: JSON.stringify(patch),
    });
  }

  async forkSession(sessionId: string): Promise<{ session_id: string; fork_id: string }> {
    return this.bridge.request(`/v1/app/sessions/${encodeURIComponent(sessionId)}/continue`, {
      method: 'POST',
      headers: { 'Idempotency-Key': generateIdempotencyKey('fork') },
    });
  }

  async deleteSession(
    sessionId: string,
    cascadeForks = false,
  ): Promise<{ deleted: boolean; deleted_session_ids?: string[] }> {
    return this.bridge.request(
      `/v1/app/sessions/${encodeURIComponent(sessionId)}?cascade_forks=${cascadeForks ? 'true' : 'false'}`,
      { method: 'DELETE' },
    );
  }

  async getCommandCatalog(): Promise<CommandCatalogResponse> {
    const headers: Record<string, string> = {};
    if (this.cachedCommandsETag) {
      headers['If-None-Match'] = this.cachedCommandsETag;
    }
    const resp = await this.bridge.requestRaw('/v1/app/commands', { method: 'GET', headers });
    if (resp.status === 304 && this.cachedCommands) {
      return this.cachedCommands;
    }
    if (resp.status < 200 || resp.status >= 300) {
      return { commands: [], groups: [] };
    }
    const data = await resp.json<CommandCatalogResponse>();
    this.cachedCommands = data;
    this.cachedCommandsETag = resp.headers.get('ETag');
    return data;
  }

  async uploadAttachment(sessionId: string, file: File): Promise<AttachmentUploadResponse> {
    const buf = await file.arrayBuffer();
    const bytes = new Uint8Array(buf);
    const sha = await sha256Hex(bytes);
    const res = await this.bridge.request<AttachmentUploadResponse>('/v1/app/attachments', {
      method: 'POST',
      headers: {
        'Content-Type': file.type || 'application/octet-stream',
        'X-Aura-Session': sessionId,
        'X-Aura-Upload-Key': generateIdempotencyKey('att'),
        'X-Aura-Content-SHA256': sha,
        'X-Aura-Filename': file.name,
      },
      body: bytes,
    });
    return {
      ...res,
      filename: res.filename || file.name,
      media_type: res.media_type || file.type || 'application/octet-stream',
      size_bytes: res.size_bytes ?? file.size,
    };
  }

  async fetchAttachmentBytes(artifactId: string): Promise<{ bytes: Uint8Array; mediaType: string }> {
    const resp = await this.bridge.requestBinary(`/v1/app/attachments/${encodeURIComponent(artifactId)}`, {
      method: 'GET',
    });
    if (resp.status < 200 || resp.status >= 300) {
      throw new AuraApiError(resp.status, 'attachment_fetch_failed', `Failed to load attachment (${resp.status})`);
    }
    return {
      bytes: resp.bytes,
      mediaType: resp.headers.get('content-type') || 'application/octet-stream',
    };
  }

  async listApprovals(): Promise<ApprovalCard[]> {
    const res = await this.bridge.request<{ approvals: ApprovalCard[] }>('/v1/app/approvals', { method: 'GET' });
    return res.approvals || [];
  }

  async getApproval(tokenId: string): Promise<ApprovalCard> {
    return this.bridge.request<ApprovalCard>(`/v1/app/approvals/${encodeURIComponent(tokenId)}`, { method: 'GET' });
  }

  async challengeApproval(
    tokenId: string,
    action: 'approve' | 'allow_standing' | 'allow_scoped' = 'approve',
  ): Promise<ApprovalChallengeResponse> {
    return this.bridge.request<ApprovalChallengeResponse>(
      `/v1/app/approvals/${encodeURIComponent(tokenId)}/challenge`,
      {
        method: 'POST',
        body: JSON.stringify({ action }),
      },
    );
  }

  async resolveApproval(
    tokenId: string,
    payload: {
      action: ApprovalResolveAction;
      arguments_digest: string;
      preview_digest?: string;
      unlock_proof?: UnlockProof;
      note?: string;
    },
  ): Promise<{ token_id: string; decision: string }> {
    return this.bridge.request(`/v1/app/approvals/${encodeURIComponent(tokenId)}/resolve`, {
      method: 'POST',
      body: JSON.stringify(payload),
    });
  }

  async listClarifications(): Promise<ClarificationItem[]> {
    const res = await this.bridge.request<{ clarifications: ClarificationItem[] }>('/v1/app/clarifications', {
      method: 'GET',
    });
    return res.clarifications || [];
  }

  async getClarification(tokenId: string): Promise<ClarificationItem> {
    return this.bridge.request<ClarificationItem>(`/v1/app/clarifications/${encodeURIComponent(tokenId)}`, {
      method: 'GET',
    });
  }

  async answerClarification(
    tokenId: string,
    payload: {
      status?: string;
      free_text?: string;
      answers?: Array<{ id: string; prompt: string; selected: string[]; other_text?: string }>;
      op?: string;
      question_index?: number;
      option_index?: number;
    },
  ): Promise<{ clarification: ClarificationItem; terminal: boolean }> {
    return this.bridge.request(`/v1/app/clarifications/${encodeURIComponent(tokenId)}/answer`, {
      method: 'POST',
      body: JSON.stringify(payload),
    });
  }

  async listActivityRuns(params?: {
    kind?: 'all' | 'center' | 'staff' | 'child';
    sessionId?: string;
    includeTerminal?: boolean;
    limit?: number;
  }): Promise<ActivityRunsResponse> {
    const q = new URLSearchParams();
    if (params?.kind) q.set('kind', params.kind);
    if (params?.sessionId) q.set('session_id', params.sessionId);
    if (params?.includeTerminal !== undefined) q.set('include_terminal', String(params.includeTerminal));
    if (params?.limit) q.set('limit', String(params.limit));
    const qs = q.toString();
    return this.bridge.request<ActivityRunsResponse>(`/v1/app/activity/runs${qs ? `?${qs}` : ''}`, {
      method: 'GET',
    });
  }

  async getActivityTrace(kind: string, id: string, limit = 100): Promise<ActivityTraceResponse> {
    return this.bridge.request<ActivityTraceResponse>(
      `/v1/app/activity/runs/${encodeURIComponent(kind)}/${encodeURIComponent(id)}/trace?limit=${limit}`,
      { method: 'GET' },
    );
  }

  async listTeamGroups(params?: {
    view?: TeamGroupsView;
    sessionId?: string;
    limit?: number;
  }): Promise<TeamGroupsResponse> {
    const q = new URLSearchParams();
    if (params?.view) q.set('view', params.view);
    if (params?.sessionId) q.set('session_id', params.sessionId);
    if (params?.limit) q.set('limit', String(params.limit));
    const qs = q.toString();
    const res = await this.bridge.request<TeamGroupsResponse>(
      `/v1/app/team/groups${qs ? `?${qs}` : ''}`,
      { method: 'GET' },
    );
    return {
      generated_at: res?.generated_at || '',
      groups: Array.isArray(res?.groups) ? res.groups : [],
    };
  }

  async getTeamGroup(groupId: string): Promise<TeamGroup> {
    return this.bridge.request<TeamGroup>(
      `/v1/app/team/groups/${encodeURIComponent(groupId)}`,
      { method: 'GET' },
    );
  }

  async getTeamTaskDetail(childId: string, limit = 50): Promise<TeamTaskDetailResponse> {
    const q = new URLSearchParams();
    if (limit) q.set('limit', String(limit));
    const qs = q.toString();
    const res = await this.bridge.request<TeamTaskDetailResponse>(
      `/v1/app/team/tasks/${encodeURIComponent(childId)}${qs ? `?${qs}` : ''}`,
      { method: 'GET' },
    );
    return {
      ...res,
      events: Array.isArray(res?.events) ? res.events : [],
    };
  }

  async listCanvasPanels(sessionId?: string): Promise<CanvasPanel[]> {
    const q = sessionId ? `?session_id=${encodeURIComponent(sessionId)}` : '';
    const res = await this.bridge.request<{ panels: CanvasPanel[] }>(`/v1/app/canvas/panels${q}`, {
      method: 'GET',
    });
    return res.panels || [];
  }

  async interactCanvasPanel(panelId: string, input: CanvasInteractInput): Promise<CanvasInteractResponse> {
    const idempotencyKey = input.idempotency_key || generateIdempotencyKey('canvas');
    return this.bridge.request<CanvasInteractResponse>(
      `/v1/app/canvas/panels/${encodeURIComponent(panelId)}/interact`,
      {
        method: 'POST',
        headers: { 'Idempotency-Key': idempotencyKey },
        body: JSON.stringify({ ...input, idempotency_key: idempotencyKey }),
      },
    );
  }

  async actionCanvasPanel(panelId: string, input: CanvasActionInput): Promise<{ panel: CanvasPanel; submitted_turn: boolean }> {
    return this.bridge.request(`/v1/app/canvas/panels/${encodeURIComponent(panelId)}/action`, {
      method: 'POST',
      body: JSON.stringify(input),
    });
  }

  async dismissCanvasPanel(panelId: string): Promise<void> {
    await this.bridge.request(`/v1/app/canvas/panels/${encodeURIComponent(panelId)}`, {
      method: 'DELETE',
    });
  }

  async getWorkspaceTree(
    path = '',
    depth = 3,
    scope?: { projectId?: string; sessionId?: string; folder?: string },
  ): Promise<WorkspaceTreeResponse> {
    const q = new URLSearchParams();
    if (scope?.projectId) q.set('project_id', scope.projectId);
    if (scope?.sessionId) q.set('session_id', scope.sessionId);
    if (scope?.folder) q.set('folder', scope.folder);
    if (path) q.set('path', path);
    q.set('depth', String(depth));
    return this.bridge.request<WorkspaceTreeResponse>(`/v1/app/workspace/tree?${q.toString()}`, {
      method: 'GET',
    });
  }

  async getWorkspaceFile(
    path: string,
    scope?: { projectId?: string; sessionId?: string; folder?: string },
  ): Promise<WorkspaceFileResponse> {
    const q = new URLSearchParams();
    q.set('path', path);
    if (scope?.projectId) q.set('project_id', scope.projectId);
    if (scope?.sessionId) q.set('session_id', scope.sessionId);
    if (scope?.folder) q.set('folder', scope.folder);
    return this.bridge.request<WorkspaceFileResponse>(`/v1/app/workspace/file?${q.toString()}`, {
      method: 'GET',
    });
  }

  async getWorkspaceDiff(params?: {
    checkpointId?: string;
    worktree?: string;
    projectId?: string;
    sessionId?: string;
    folder?: string;
    signal?: AbortSignal;
  }): Promise<WorkspaceDiffResponse> {
    const q = new URLSearchParams();
    if (params?.projectId) q.set('project_id', params.projectId);
    if (params?.sessionId) q.set('session_id', params.sessionId);
    if (params?.folder) q.set('folder', params.folder);
    if (params?.checkpointId) q.set('checkpoint_id', params.checkpointId);
    if (params?.worktree) q.set('worktree', params.worktree);
    const qs = q.toString();
    return this.bridge.request<WorkspaceDiffResponse>(`/v1/app/workspace/diff${qs ? `?${qs}` : ''}`, {
      method: 'GET',
      signal: params?.signal,
    });
  }

  async listWorkspaceCheckpoints(
    sessionId: string,
    scope?: { projectId?: string; folder?: string },
  ): Promise<WorkspaceCheckpoint[]> {
    const q = new URLSearchParams();
    q.set('session_id', sessionId);
    if (scope?.projectId) q.set('project_id', scope.projectId);
    if (scope?.folder) q.set('folder', scope.folder);
    const res = await this.bridge.request<{ checkpoints: WorkspaceCheckpoint[] }>(
      `/v1/app/workspace/checkpoints?${q.toString()}`,
      { method: 'GET' },
    );
    return res.checkpoints || [];
  }

  async previewOperation(
    operationId: string,
    input: unknown,
    sessionId?: string,
  ): Promise<OperationPreviewResponse> {
    return this.bridge.request<OperationPreviewResponse>(
      `/v1/app/operations/${encodeURIComponent(operationId)}/preview`,
      {
        method: 'POST',
        body: JSON.stringify({ input, ...(sessionId ? { session_id: sessionId } : {}) }),
      },
    );
  }

  async challengeOperation(
    operationId: string,
    requestDigest: string,
    previewDigest: string,
  ): Promise<OperationChallenge> {
    return this.bridge.request<OperationChallenge>(
      `/v1/app/operations/${encodeURIComponent(operationId)}/challenge`,
      {
        method: 'POST',
        body: JSON.stringify({ request_digest: requestDigest, preview_digest: previewDigest }),
      },
    );
  }

  async executeOperation(
    operationId: string,
    payload: {
      input?: unknown;
      session_id?: string;
      preview_digest?: string;
      unlock_proof?: UnlockProof;
    },
  ): Promise<OperationExecuteResponse> {
    const path = `/v1/app/operations/${encodeURIComponent(operationId)}`;
    try {
      return await this.bridge.request<OperationExecuteResponse>(path, {
        method: 'POST',
        headers: { 'Idempotency-Key': generateIdempotencyKey('op') },
        body: JSON.stringify(payload),
      });
    } catch (err) {
      if (err instanceof AuraApiError && err.status >= 500) {
        reportApiFailure({
          path,
          status: err.status,
          code: err.code,
          message: err.message,
          operationId,
        });
      }
      throw err;
    }
  }

  async executeUnlockedOperation(
    operationId: string,
    input: unknown,
    opts?: { sessionId?: string; deviceId?: string },
  ): Promise<OperationExecuteResponse> {
    const preview = await this.previewOperation(operationId, input, opts?.sessionId);
    let unlockProof: UnlockProof | undefined;
    if (preview.unlock_required) {
      const challenge =
        preview.unlock_challenge ||
        (await this.challengeOperation(operationId, preview.request_digest, preview.preview_digest));
      unlockProof = await this.bridge.signUnlockChallenge({
        domain: 'operation',
        nonce: challenge.nonce,
        deviceId: challenge.device_id || opts?.deviceId || '',
        operationId,
        requestDigest: preview.request_digest,
        previewDigest: preview.preview_digest,
        webauthnOptions: challenge.webauthn_options || preview.webauthn_options,
      });
    }
    return this.executeOperation(operationId, {
      input: preview.input ?? input,
      session_id: opts?.sessionId,
      preview_digest: preview.preview_digest || undefined,
      ...(unlockProof ? { unlock_proof: unlockProof } : {}),
    });
  }

  async pauseReviewer(): Promise<{ paused: boolean; paused_at?: string }> {
    return this.bridge.request('/v1/app/reviewer/pause', { method: 'POST' });
  }

  async challengeReviewerResume(): Promise<{ device_id: string; nonce: string; expires_at: string }> {
    return this.bridge.request('/v1/app/reviewer/resume/challenge', { method: 'POST' });
  }

  async resumeReviewer(unlockProof: UnlockProof): Promise<{ paused: boolean }> {
    return this.bridge.request('/v1/app/reviewer/resume', {
      method: 'POST',
      body: JSON.stringify({ unlock_proof: unlockProof }),
    });
  }

  async undoReviewerRule(ruleId: string, reason: string): Promise<{ rule_id: string; enabled: boolean }> {
    return this.bridge.request(`/v1/app/reviewer/rules/${encodeURIComponent(ruleId)}/undo`, {
      method: 'POST',
      body: JSON.stringify({ reason }),
    });
  }

  async listNodeTargets(): Promise<NodeTarget[]> {
    const res = await this.bridge.request<{ targets?: NodeTarget[]; nodes?: NodeTarget[] }>('/v1/app/node/targets', {
      method: 'GET',
    });
    return res.targets || res.nodes || [];
  }

  async approveNodeWorkspace(deviceId: string, alias: string): Promise<{ approval_token_id: string }> {
    return this.bridge.request(
      `/v1/app/node/${encodeURIComponent(deviceId)}/workspaces/${encodeURIComponent(alias)}/approve`,
      { method: 'POST', body: JSON.stringify({}) },
    );
  }

  async disableNodeWorkspace(deviceId: string, alias: string): Promise<{ disabled?: boolean; owner_enabled?: boolean }> {
    return this.bridge.request(
      `/v1/app/node/${encodeURIComponent(deviceId)}/workspaces/${encodeURIComponent(alias)}/disable`,
      { method: 'POST', body: JSON.stringify({}) },
    );
  }

  async panicNode(deviceId: string, reason = 'operator_panic'): Promise<{ device_id: string; panic_halted: boolean }> {
    return this.bridge.request(`/v1/app/node/${encodeURIComponent(deviceId)}/panic`, {
      method: 'POST',
      body: JSON.stringify({ reason }),
    });
  }

  async resumeNode(
    deviceId: string,
    payload: {
      request_digest: string;
      preview_digest?: string;
      unlock_proof: UnlockProof;
    },
  ): Promise<{ device_id: string; panic_halted: boolean }> {
    return this.bridge.request(`/v1/app/node/${encodeURIComponent(deviceId)}/resume`, {
      method: 'POST',
      body: JSON.stringify(payload),
    });
  }

  async listNodeCapabilities(deviceId?: string): Promise<{ device_id: string; capabilities: unknown[] }> {
    const q = deviceId ? `?device_id=${encodeURIComponent(deviceId)}` : '';
    return this.bridge.request(`/v1/app/node/capabilities${q}`, { method: 'GET' });
  }

  async toggleNodeCapability(
    capabilityId: string,
    enabled: boolean,
    deviceId?: string,
  ): Promise<unknown> {
    const action = enabled ? 'enable' : 'disable';
    return this.bridge.request(`/v1/app/node/capabilities/${encodeURIComponent(capabilityId)}/${action}`, {
      method: 'POST',
      body: JSON.stringify(deviceId ? { device_id: deviceId } : {}),
    });
  }

  async abortDesktopSession(sessionId: string, reason = 'owner_remote_panic'): Promise<unknown> {
    return this.bridge.request(`/v1/app/desktop/sessions/${encodeURIComponent(sessionId)}/abort`, {
      method: 'POST',
      body: JSON.stringify({ reason }),
    });
  }

  async pauseDesktopSession(sessionId: string): Promise<unknown> {
    return this.bridge.request(`/v1/app/desktop/sessions/${encodeURIComponent(sessionId)}/pause`, {
      method: 'POST',
    });
  }

  async resumeDesktopSession(sessionId: string): Promise<unknown> {
    return this.bridge.request(`/v1/app/desktop/sessions/${encodeURIComponent(sessionId)}/resume`, {
      method: 'POST',
    });
  }

  async getConfig(section?: string): Promise<ConfigDocumentResponse> {
    const q = section ? `?section=${encodeURIComponent(section)}` : '';
    return this.bridge.request<ConfigDocumentResponse>(`/v1/app/config${q}`, { method: 'GET' });
  }

  async getMemoryAboutTimezone(): Promise<string> {
    const res = await this.bridge.request<{ about?: { timezone?: unknown } }>(
      '/v1/app/memory?limit=1',
      { method: 'GET' },
    );
    return typeof res?.about?.timezone === 'string' ? res.about.timezone.trim() : '';
  }

  async getSchema(): Promise<{ schema: JsonSchemaNode; etag: string | null }> {
    const headers: Record<string, string> = {};
    if (this.cachedSchemaETag) {
      headers['If-None-Match'] = this.cachedSchemaETag;
    }
    const resp = await this.bridge.requestRaw('/v1/app/config/schema', { method: 'GET', headers });
    if (resp.status === 304 && this.cachedSchema) {
      return { schema: this.cachedSchema, etag: this.cachedSchemaETag };
    }
    if (resp.status < 200 || resp.status >= 300) {
      throw new AuraApiError(resp.status, 'schema_unavailable', 'Failed to load configuration schema');
    }
    const schema = await resp.json<JsonSchemaNode>();
    this.cachedSchema = schema;
    this.cachedSchemaETag = resp.headers.get('ETag');
    return { schema, etag: this.cachedSchemaETag };
  }

  async validatePatch(
    baseRevision: number,
    patch: Record<string, unknown>,
    meshScope?: 'global' | 'node_local',
  ): Promise<PatchPlan> {
    return this.bridge.request<PatchPlan>('/v1/app/config/validate', {
      method: 'POST',
      body: JSON.stringify({ base_revision: baseRevision, patch, mesh_scope: meshScope }),
    });
  }

  async issueChallenge(
    actionKind: string,
    baseRevision: number,
    payloadSHA256: string,
  ): Promise<ConfigChallengeResponse> {
    return this.bridge.request<ConfigChallengeResponse>('/v1/app/config/challenge', {
      method: 'POST',
      body: JSON.stringify({
        action_kind: actionKind,
        base_revision: baseRevision,
        payload_sha256: payloadSHA256,
      }),
    });
  }

  async applyPatch(params: {
    baseRevision: number;
    patch: Record<string, unknown>;
    meshScope?: 'global' | 'node_local';
    reason?: string;
    unlockProof?: UnlockProof;
    restartAfterApply?: boolean;
  }): Promise<ConfigApplyResponse> {
    return this.bridge.request<ConfigApplyResponse>('/v1/app/config/apply', {
      method: 'POST',
      body: JSON.stringify({
        base_revision: params.baseRevision,
        patch: params.patch,
        mesh_scope: params.meshScope,
        reason: params.reason,
        unlock_proof: params.unlockProof,
        ...(params.restartAfterApply ? { restart_after_apply: true } : {}),
      }),
    });
  }

  async listRevisions(limit = 50): Promise<ConfigRevision[]> {
    const res = await this.bridge.request<{ revisions: ConfigRevision[] }>(
      `/v1/app/config/revisions?limit=${limit}`,
      { method: 'GET' },
    );
    return res.revisions || [];
  }

  async rollback(params: {
    baseRevision: number;
    targetRevision: number;
    reason?: string;
    unlockProof?: UnlockProof;
  }): Promise<ConfigApplyResponse> {
    return this.bridge.request<ConfigApplyResponse>('/v1/app/config/rollback', {
      method: 'POST',
      body: JSON.stringify({
        base_revision: params.baseRevision,
        target_revision: params.targetRevision,
        reason: params.reason,
        unlock_proof: params.unlockProof,
      }),
    });
  }

  async exportYAML(): Promise<{ yaml: string; revision: string | null }> {
    const resp = await this.bridge.requestRaw('/v1/app/config/export', { method: 'GET' });
    if (resp.status < 200 || resp.status >= 300) {
      throw new AuraApiError(resp.status, 'export_failed', 'Failed to export YAML');
    }
    return {
      yaml: await resp.text(),
      revision: resp.headers.get('X-Aura-Config-Revision'),
    };
  }

  async importYAML(params: {
    baseRevision: number;
    yaml: string;
    reason?: string;
    unlockProof?: UnlockProof;
  }): Promise<ConfigApplyResponse> {
    return this.bridge.request<ConfigApplyResponse>('/v1/app/config/import', {
      method: 'POST',
      body: JSON.stringify({
        base_revision: params.baseRevision,
        yaml: params.yaml,
        reason: params.reason,
        unlock_proof: params.unlockProof,
      }),
    });
  }

  async listSecrets(): Promise<SecretMeta[]> {
    const res = await this.bridge.request<{ secrets: SecretMeta[] }>('/v1/app/secrets', { method: 'GET' });
    return res.secrets || [];
  }

  async listLegacySecrets(): Promise<LegacySecretsResponse> {
    const res = await this.bridge.request<LegacySecretsResponse>('/v1/app/secrets/legacy', { method: 'GET' });
    const items = Array.isArray(res.items) ? res.items : [];
    return {
      count: typeof res.count === 'number' ? res.count : items.length,
      items,
    };
  }

  async migrateLegacySecrets(req: SecretMigrateRequest): Promise<SecretMigrateResponse> {
    return this.bridge.request<SecretMigrateResponse>('/v1/app/secrets/migrate', {
      method: 'POST',
      body: JSON.stringify(req),
    });
  }

  async putSecret(params: {
    name: string;
    value: string;
    meshScope?: 'global' | 'node_local';
    unlockProof: UnlockProof;
  }): Promise<SecretMeta> {
    return this.bridge.request<SecretMeta>('/v1/app/secrets', {
      method: 'POST',
      body: JSON.stringify({
        name: params.name,
        value: params.value,
        mesh_scope: params.meshScope || 'global',
        unlock_proof: params.unlockProof,
      }),
    });
  }

  async deleteSecret(name: string, force: boolean, unlockProof: UnlockProof): Promise<void> {
    await this.bridge.request(`/v1/app/secrets/${encodeURIComponent(name)}`, {
      method: 'DELETE',
      body: JSON.stringify({ force, unlock_proof: unlockProof }),
    });
  }

  async testConnection(params: {
    kind: string;
    provider?: string;
    protocol?: string;
    baseUrl?: string;
    credentialRef?: string;
    transientCredential?: string;
    allowPrivateEndpoint?: boolean;
    unlockProof?: UnlockProof;
  }): Promise<TestConnectionResponse> {
    return this.bridge.request<TestConnectionResponse>('/v1/app/config/test-connection', {
      method: 'POST',
      body: JSON.stringify({
        kind: params.kind,
        provider: params.provider,
        protocol: params.protocol,
        base_url: params.baseUrl,
        credential_ref: params.credentialRef,
        transient_credential: params.transientCredential,
        allow_private_endpoint: params.allowPrivateEndpoint,
        unlock_proof: params.unlockProof,
      }),
    });
  }

  async discoverModels(params: DiscoverModelsRequest): Promise<DiscoverModelsResponse> {
    return this.bridge.request<DiscoverModelsResponse>('/v1/app/config/discover-models', {
      method: 'POST',
      body: JSON.stringify({
        provider: params.provider || undefined,
        protocol: params.protocol || undefined,
        base_url: params.base_url || undefined,
        credential_ref: params.credential_ref || undefined,
        transient_credential: params.transient_credential || undefined,
        allow_private_endpoint: params.allow_private_endpoint || undefined,
        unlock_proof: params.unlock_proof || undefined,
      }),
    });
  }

  async reportClientErrors(events: ClientErrorReport[]): Promise<ClientErrorIntakeResponse> {
    return this.bridge.request<ClientErrorIntakeResponse>('/v1/app/diagnostics/client-errors', {
      method: 'POST',
      body: JSON.stringify({ events }),
    });
  }

  async listClientErrors(params?: {
    status?: string;
    platform?: string;
    severity?: string;
    limit?: number;
    cursor?: string;
  }): Promise<ClientErrorsListResponse> {
    const q = new URLSearchParams();
    if (params?.status) q.set('status', params.status);
    if (params?.platform) q.set('platform', params.platform);
    if (params?.severity) q.set('severity', params.severity);
    if (params?.limit) q.set('limit', String(params.limit));
    if (params?.cursor) q.set('cursor', params.cursor);
    const qs = q.toString();
    const res = await this.bridge.request<ClientErrorsListResponse>(
      `/v1/app/diagnostics/client-errors${qs ? `?${qs}` : ''}`,
      { method: 'GET' },
    );
    return {
      summary: res.summary || { open_groups: 0, fatal_groups_24h: 0, events_24h: 0 },
      health_findings: res.health_findings || [],
      groups: res.groups || [],
      next_cursor: res.next_cursor,
    };
  }

  async getClientErrorDetail(groupId: string): Promise<ClientErrorDetailResponse> {
    return this.bridge.request<ClientErrorDetailResponse>(
      `/v1/app/diagnostics/client-errors/${encodeURIComponent(groupId)}`,
      { method: 'GET' },
    );
  }

  async updateClientErrorStatus(
    groupId: string,
    status: ClientErrorStatus,
  ): Promise<{ group: ClientErrorGroupView }> {
    return this.bridge.request<{ group: ClientErrorGroupView }>(
      `/v1/app/diagnostics/client-errors/${encodeURIComponent(groupId)}`,
      {
        method: 'PATCH',
        body: JSON.stringify({ status }),
      },
    );
  }

  async promoteClientErrorToLimitation(
    groupId: string,
    note?: string,
  ): Promise<{ group: ClientErrorGroupView; limitation_entry_id: string }> {
    return this.bridge.request<{ group: ClientErrorGroupView; limitation_entry_id: string }>(
      `/v1/app/diagnostics/client-errors/${encodeURIComponent(groupId)}/promote-limitation`,
      {
        method: 'POST',
        body: JSON.stringify(note ? { note } : {}),
      },
    );
  }

  async deleteClientError(groupId: string): Promise<{ deleted: boolean; id: string }> {
    return this.bridge.request<{ deleted: boolean; id: string }>(
      `/v1/app/diagnostics/client-errors/${encodeURIComponent(groupId)}`,
      { method: 'DELETE' },
    );
  }

  async restartSystem(reason: string, unlockProof: UnlockProof): Promise<{ restarting: boolean }> {
    return this.bridge.request<{ restarting: boolean }>('/v1/app/system/restart', {
      method: 'POST',
      body: JSON.stringify({ reason, unlock_proof: unlockProof }),
    });
  }

  async getSystemCapabilities(): Promise<SystemCapabilitiesResponse> {
    return this.bridge.request<SystemCapabilitiesResponse>('/v1/app/system/capabilities', {
      method: 'GET',
    });
  }

  async checkServerUpdate(opts?: {
    refresh?: boolean;
    channel?: 'stable' | 'preview';
  }): Promise<SystemUpdateCheckResponse> {
    const q = new URLSearchParams();
    if (opts?.refresh) q.set('refresh', 'true');
    if (opts?.channel) q.set('channel', opts.channel);
    const qs = q.toString();
    return this.bridge.request<SystemUpdateCheckResponse>(
      `/v1/app/system/update/check${qs ? `?${qs}` : ''}`,
      { method: 'GET' },
    );
  }

  async createServerUpdateChallenge(
    payload: SystemUpdateChallengeRequest,
  ): Promise<SystemUpdateChallengeResponse> {
    return this.bridge.request<SystemUpdateChallengeResponse>('/v1/app/system/update/challenge', {
      method: 'POST',
      body: JSON.stringify(payload),
    });
  }

  async applyServerUpdate(
    payload: SystemUpdateApplyRequest,
    idempotencyKey?: string,
  ): Promise<SystemUpdateJobAcceptedResponse> {
    return this.bridge.request<SystemUpdateJobAcceptedResponse>('/v1/app/system/update/apply', {
      method: 'POST',
      headers: {
        'Idempotency-Key': idempotencyKey || generateIdempotencyKey('sysupd'),
      },
      body: JSON.stringify(payload),
    });
  }

  async getServerUpdateStatus(): Promise<SystemUpdateStatusResponse> {
    return this.bridge.request<SystemUpdateStatusResponse>('/v1/app/system/update/status', {
      method: 'GET',
    });
  }

  async rollbackServerUpdate(
    payload: SystemUpdateRollbackRequest,
    idempotencyKey?: string,
  ): Promise<SystemUpdateJobAcceptedResponse> {
    return this.bridge.request<SystemUpdateJobAcceptedResponse>('/v1/app/system/update/rollback', {
      method: 'POST',
      headers: {
        'Idempotency-Key': idempotencyKey || generateIdempotencyKey('sysrb'),
      },
      body: JSON.stringify(payload),
    });
  }

  async setAvatarProfile(
    agentId: string,
    payload: {
      preset_id: string;
      display_scope: string;
      render_quality: string;
      accent_token: string;
    },
  ): Promise<{ profile: Record<string, unknown> }> {
    return this.bridge.request(`/v1/app/avatars/profiles/${encodeURIComponent(agentId)}`, {
      method: 'PUT',
      body: JSON.stringify(payload),
    });
  }

  async beginWebAuthnRegistration(): Promise<WebAuthnCreationOptions> {
    return this.bridge.request<WebAuthnCreationOptions>('/v1/app/webauthn/register/begin', {
      method: 'POST',
    });
  }

  async finishWebAuthnRegistration(payload: {
    id: string;
    rawId: string;
    type: 'public-key';
    response: { clientDataJSON: string; attestationObject: string; transports?: string[] };
  }): Promise<WebAuthnCredentialInfo> {
    return this.bridge.request<WebAuthnCredentialInfo>('/v1/app/webauthn/register/finish', {
      method: 'POST',
      body: JSON.stringify(payload),
    });
  }

  async listWebAuthnCredentials(): Promise<WebAuthnCredentialInfo[]> {
    const res = await this.bridge.request<{ credentials: WebAuthnCredentialInfo[] }>('/v1/app/webauthn/credentials', {
      method: 'GET',
    });
    return res.credentials || [];
  }

  async requestDesktopNodePolicy(
    deviceId: string,
    payload: DesktopPolicyUpdateRequest,
  ): Promise<DesktopPolicyPendingResponse> {
    return this.bridge.request<DesktopPolicyPendingResponse>(
      `/v1/app/desktop/nodes/${encodeURIComponent(deviceId)}/policy`,
      {
        method: 'POST',
        body: JSON.stringify(payload),
      },
    );
  }

  async getAstralProfile(): Promise<AstralProfileResponse> {
    return this.bridge.request<AstralProfileResponse>('/v1/app/desktop/astral/profile', {
      method: 'GET',
    });
  }

  async probeAstralGrounder(
    payload: AstralGrounderProbeRequest,
  ): Promise<AstralGrounderProbeResponse> {
    return this.bridge.request<AstralGrounderProbeResponse>(
      '/v1/app/desktop/astral/grounder/probe',
      {
        method: 'POST',
        body: JSON.stringify(payload),
      },
    );
  }

  async getInbox(params?: {
    view?: InboxView;
    sessionId?: string;
    cursor?: string;
    limit?: number;
  }): Promise<InboxListResponse> {
    const q = new URLSearchParams();
    if (params?.view) q.set('view', params.view);
    if (params?.sessionId) q.set('session_id', params.sessionId);
    if (params?.cursor) q.set('cursor', params.cursor);
    if (params?.limit) q.set('limit', String(params.limit));
    const qs = q.toString();
    return this.bridge.request<InboxListResponse>(`/v1/app/inbox${qs ? `?${qs}` : ''}`, {
      method: 'GET',
    });
  }

  async getInboxItem(kind: string, id: string): Promise<InboxItemResponse> {
    return this.bridge.request<InboxItemResponse>(
      `/v1/app/inbox/${encodeURIComponent(kind)}/${encodeURIComponent(id)}`,
      { method: 'GET' },
    );
  }

  async markInboxSeen(payload: { ids?: string[]; all_before?: string }): Promise<void> {
    await this.bridge.request<void>('/v1/app/inbox/seen', {
      method: 'POST',
      body: JSON.stringify(payload),
    });
  }

  async challengeInboxEffect(
    id: string,
    outcome: 'succeeded' | 'failed',
  ): Promise<InboxEffectChallengeResponse> {
    return this.bridge.request<InboxEffectChallengeResponse>(
      `/v1/app/inbox/effects/${encodeURIComponent(id)}/challenge`,
      {
        method: 'POST',
        body: JSON.stringify({ outcome }),
      },
    );
  }

  async markInboxEffect(
    id: string,
    payload: {
      outcome: 'succeeded' | 'failed';
      request_digest?: string;
      preview_digest?: string;
      unlock_proof?: UnlockProof;
    },
  ): Promise<InboxEffectMarkResponse> {
    return this.bridge.request<InboxEffectMarkResponse>(
      `/v1/app/inbox/effects/${encodeURIComponent(id)}/mark`,
      {
        method: 'POST',
        body: JSON.stringify(payload),
      },
    );
  }

  async unlockAndMarkInboxEffect(
    id: string,
    outcome: 'succeeded' | 'failed',
    opts?: { deviceId?: string },
  ): Promise<InboxEffectMarkResponse> {
    const challenge = await this.challengeInboxEffect(id, outcome);
    const unlockProof = await this.bridge.signUnlockChallenge({
      domain: 'operation',
      nonce: challenge.nonce,
      deviceId: challenge.device_id || opts?.deviceId || '',
      operationId: challenge.operation_id || 'inbox.effect.mark',
      requestDigest: challenge.request_digest,
      previewDigest: challenge.preview_digest,
      webauthnOptions: challenge.webauthn_options,
    });
    return this.markInboxEffect(id, {
      outcome,
      request_digest: challenge.request_digest,
      preview_digest: challenge.preview_digest,
      unlock_proof: unlockProof,
    });
  }

  async transitionDesktopSessionMode(
    sessionId: string,
    mode: 'guide' | 'copilot' | 'background',
  ): Promise<DesktopSessionModeResponse> {
    return this.bridge.request<DesktopSessionModeResponse>(
      `/v1/app/desktop/sessions/${encodeURIComponent(sessionId)}/mode`,
      {
        method: 'POST',
        body: JSON.stringify({ mode }),
      },
    );
  }
}
