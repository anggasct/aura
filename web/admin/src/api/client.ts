import type {
  ConfigApplyResponse,
  ConfigChallengeResponse,
  ConfigDocumentResponse,
  ConfigRevision,
  JsonSchemaNode,
  PatchPlan,
  SecretMeta,
  SetupClaimResponse,
  SetupStatusResponse,
  TestConnectionResponse,
  UnlockProof,
  WebAuthnCreationOptions,
  WebAuthnCredentialInfo,
} from './types';

export class AuraApiError extends Error {
  readonly status: number;
  readonly code: string;

  constructor(status: number, code: string, message: string) {
    super(message);
    this.name = 'AuraApiError';
    this.status = status;
    this.code = code;
  }
}

export function canonicalJson(value: unknown): string {
  if (value === null || typeof value !== 'object') {
    return JSON.stringify(value);
  }
  if (Array.isArray(value)) {
    return '[' + value.map((item) => canonicalJson(item)).join(',') + ']';
  }
  const entries = Object.entries(value as Record<string, unknown>)
    .filter(([, v]) => v !== undefined)
    .sort(([a], [b]) => (a < b ? -1 : a > b ? 1 : 0));
  return '{' + entries.map(([k, v]) => `${JSON.stringify(k)}:${canonicalJson(v)}`).join(',') + '}';
}

export async function sha256Hex(input: string): Promise<string> {
  const bytes = new TextEncoder().encode(input);
  const digest = await crypto.subtle.digest('SHA-256', bytes);
  return Array.from(new Uint8Array(digest))
    .map((b) => b.toString(16).padStart(2, '0'))
    .join('');
}

export class AuraControlClient {
  private token: string;
  private cachedSchema: JsonSchemaNode | null = null;
  private cachedSchemaETag: string | null = null;

  constructor(token = '') {
    this.token = token;
  }

  setToken(token: string) {
    this.token = token;
  }

  getToken(): string {
    return this.token;
  }

  private async request<T>(path: string, init: RequestInit = {}): Promise<T> {
    const headers = new Headers(init.headers);
    if (this.token) {
      headers.set('Authorization', `Bearer ${this.token}`);
    }
    if (init.body && !headers.has('Content-Type')) {
      headers.set('Content-Type', 'application/json');
    }
    const resp = await fetch(path, { ...init, headers });
    if (!resp.ok) {
      let code = 'request_failed';
      let message = resp.statusText || 'Request failed';
      try {
        const body = (await resp.json()) as { error?: { code?: string; message?: string } | string; code?: string; message?: string };
        if (typeof body.error === 'object' && body.error) {
          code = body.error.code || code;
          message = body.error.message || message;
        } else {
          code = body.code || code;
          message = body.message || (typeof body.error === 'string' ? body.error : message);
        }
      } catch {
        // Non-JSON error body
      }
      throw new AuraApiError(resp.status, code, message);
    }
    return (await resp.json()) as T;
  }

  async getSetupStatus(): Promise<SetupStatusResponse> {
    return this.request<SetupStatusResponse>('/v1/app/setup/status', { method: 'GET' });
  }

  async claimSetup(payload: {
    setup_token: string;
    device_name: string;
    platform: 'web';
    public_key_alg: string;
    public_key_b64: string;
  }): Promise<SetupClaimResponse> {
    return this.request<SetupClaimResponse>('/v1/app/setup/claim', {
      method: 'POST',
      body: JSON.stringify(payload),
    });
  }

  async getConfig(section?: string): Promise<ConfigDocumentResponse> {
    const q = section ? `?section=${encodeURIComponent(section)}` : '';
    return this.request<ConfigDocumentResponse>(`/v1/app/config${q}`, { method: 'GET' });
  }

  async getSchema(): Promise<{ schema: JsonSchemaNode; etag: string | null }> {
    const headers = new Headers();
    if (this.token) {
      headers.set('Authorization', `Bearer ${this.token}`);
    }
    if (this.cachedSchemaETag) {
      headers.set('If-None-Match', this.cachedSchemaETag);
    }
    const resp = await fetch('/v1/app/config/schema', { method: 'GET', headers });
    if (resp.status === 304 && this.cachedSchema) {
      return { schema: this.cachedSchema, etag: this.cachedSchemaETag };
    }
    if (!resp.ok) {
      throw new AuraApiError(resp.status, 'schema_unavailable', 'Failed to load configuration schema');
    }
    const schema = (await resp.json()) as JsonSchemaNode;
    this.cachedSchema = schema;
    this.cachedSchemaETag = resp.headers.get('ETag');
    return { schema, etag: this.cachedSchemaETag };
  }

  async validatePatch(
    baseRevision: number,
    patch: Record<string, unknown>,
    meshScope?: 'global' | 'node_local',
  ): Promise<PatchPlan> {
    return this.request<PatchPlan>('/v1/app/config/validate', {
      method: 'POST',
      body: JSON.stringify({ base_revision: baseRevision, patch, mesh_scope: meshScope }),
    });
  }

  async issueChallenge(
    actionKind: string,
    baseRevision: number,
    payloadSHA256: string,
  ): Promise<ConfigChallengeResponse> {
    return this.request<ConfigChallengeResponse>('/v1/app/config/challenge', {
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
  }): Promise<ConfigApplyResponse> {
    return this.request<ConfigApplyResponse>('/v1/app/config/apply', {
      method: 'POST',
      body: JSON.stringify({
        base_revision: params.baseRevision,
        patch: params.patch,
        mesh_scope: params.meshScope,
        reason: params.reason,
        unlock_proof: params.unlockProof,
      }),
    });
  }

  async listRevisions(limit = 50): Promise<ConfigRevision[]> {
    const res = await this.request<{ revisions: ConfigRevision[] }>(`/v1/app/config/revisions?limit=${limit}`, {
      method: 'GET',
    });
    return res.revisions || [];
  }

  async rollback(params: {
    baseRevision: number;
    targetRevision: number;
    reason?: string;
    unlockProof?: UnlockProof;
  }): Promise<ConfigApplyResponse> {
    return this.request<ConfigApplyResponse>('/v1/app/config/rollback', {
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
    const headers = new Headers();
    if (this.token) {
      headers.set('Authorization', `Bearer ${this.token}`);
    }
    const resp = await fetch('/v1/app/config/export', { method: 'GET', headers });
    if (!resp.ok) {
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
    return this.request<ConfigApplyResponse>('/v1/app/config/import', {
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
    const res = await this.request<{ secrets: SecretMeta[] }>('/v1/app/secrets', { method: 'GET' });
    return res.secrets || [];
  }

  async putSecret(params: {
    name: string;
    value: string;
    meshScope?: 'global' | 'node_local';
    unlockProof: UnlockProof;
  }): Promise<SecretMeta> {
    return this.request<SecretMeta>('/v1/app/secrets', {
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
    await this.request(`/v1/app/secrets/${encodeURIComponent(name)}`, {
      method: 'DELETE',
      body: JSON.stringify({ force, unlock_proof: unlockProof }),
    });
  }

  async testConnection(params: {
    kind: string;
    provider?: string;
    baseUrl?: string;
    credentialRef?: string;
    transientCredential?: string;
    allowPrivateEndpoint?: boolean;
    unlockProof?: UnlockProof;
  }): Promise<TestConnectionResponse> {
    return this.request<TestConnectionResponse>('/v1/app/config/test-connection', {
      method: 'POST',
      body: JSON.stringify({
        kind: params.kind,
        provider: params.provider,
        base_url: params.baseUrl,
        credential_ref: params.credentialRef,
        transient_credential: params.transientCredential,
        allow_private_endpoint: params.allowPrivateEndpoint,
        unlock_proof: params.unlockProof,
      }),
    });
  }

  async restartSystem(reason: string, unlockProof: UnlockProof): Promise<{ restarting: boolean }> {
    return this.request<{ restarting: boolean }>('/v1/app/system/restart', {
      method: 'POST',
      body: JSON.stringify({ reason, unlock_proof: unlockProof }),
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
    return this.request<{ profile: Record<string, unknown> }>(
      `/v1/app/avatars/profiles/${encodeURIComponent(agentId)}`,
      {
        method: 'PUT',
        body: JSON.stringify(payload),
      },
    );
  }

  async beginWebAuthnRegistration(): Promise<WebAuthnCreationOptions> {
    return this.request<WebAuthnCreationOptions>('/v1/app/webauthn/register/begin', {
      method: 'POST',
    });
  }

  async finishWebAuthnRegistration(payload: {
    id: string;
    rawId: string;
    type: 'public-key';
    response: { clientDataJSON: string; attestationObject: string; transports?: string[] };
  }): Promise<WebAuthnCredentialInfo> {
    return this.request<WebAuthnCredentialInfo>('/v1/app/webauthn/register/finish', {
      method: 'POST',
      body: JSON.stringify(payload),
    });
  }

  async listWebAuthnCredentials(): Promise<WebAuthnCredentialInfo[]> {
    const res = await this.request<{ credentials: WebAuthnCredentialInfo[] }>('/v1/app/webauthn/credentials', {
      method: 'GET',
    });
    return res.credentials || [];
  }
}
