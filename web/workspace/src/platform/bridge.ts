import type {
  ApprovalUnlockProof,
  AstralFocusApprovalEvent,
  AstralOverlayExclusionResult,
  AstralPermissionKind,
  AstralPermissionStatus,
  AstralRunningApp,
  ConfigUnlockProof,
  DesktopDaemonStatus,
  DesktopDeviceRoleSnapshot,
  DesktopProfile,
  DesktopSetupLocalResult,
  DesktopWorkspaceEntry,
  HubFrame,
  PendingDesktopCrash,
  UnlockProof,
  WebAuthnRequestOptions,
} from '../api/types';
import {
  buildApprovalUnlockMessage,
  buildConfigApplyMessage,
  buildOperationUnlockMessage,
  buildReviewerResumeMessage,
  buildSystemUpdateMessage,
  base64ToBytes,
  bytesToBase64,
  generateRandomHex,
  signPayloadP256,
} from './crypto';
import { getWebAuthnUnlockProof, isWebAuthnSupported } from './webauthn';
import { reportApiFailure } from './telemetry';
import {
  AUDIO_TAG_OUT,
  WebSocketRealtimeClient,
  decodeBinaryAudioFrame,
  type RealtimeListeners,
  type RealtimeTransport,
} from './ws';

export class AuraApiError extends Error {
  readonly status: number;
  readonly code: string;
  readonly details?: Record<string, unknown>;

  constructor(status: number, code: string, message: string, details?: Record<string, unknown>) {
    super(message);
    this.name = 'AuraApiError';
    this.status = status;
    this.code = code;
    this.details = details;
  }
}

export class DesktopBridgeError extends Error {
  readonly code: string;

  constructor(code: string, message: string) {
    super(message);
    this.name = 'DesktopBridgeError';
    this.code = code;
  }
}

export function normalizeDesktopInvokeError(err: unknown): Error {
  if (err instanceof Error) {
    return err;
  }
  if (typeof err === 'string' && err.trim().length > 0) {
    return new DesktopBridgeError('desktop_error', err);
  }
  if (typeof err === 'object' && err !== null) {
    const record = err as Record<string, unknown>;
    const code =
      typeof record.code === 'string' && record.code.trim().length > 0
        ? record.code
        : 'desktop_error';
    const message =
      typeof record.message === 'string' && record.message.trim().length > 0
        ? record.message
        : typeof record.error === 'string' && record.error.trim().length > 0
          ? record.error
          : `Desktop command failed (${code})`;
    return new DesktopBridgeError(code, message);
  }
  return new DesktopBridgeError('desktop_error', 'Desktop command failed');
}

async function parseApiErrorResponse(resp: {
  status: number;
  json: <T>() => Promise<T>;
}): Promise<AuraApiError> {
  let code = 'request_failed';
  let message = `Request failed (${resp.status})`;
  let details: Record<string, unknown> | undefined;
  try {
    const body = await resp.json<
      Record<string, unknown> & {
        error?: { code?: string; message?: string } | string;
        code?: string;
        message?: string;
      }
    >();
    details = body;
    if (typeof body.error === 'object' && body.error) {
      code = body.error.code || code;
      message = body.error.message || message;
    } else {
      code = body.code || code;
      message = body.message || (typeof body.error === 'string' ? body.error : message);
    }
  } catch {
    message = `HTTP ${resp.status}`;
  }
  return new AuraApiError(resp.status, code, message, details);
}

export interface BridgeRequestOptions {
  method?: string;
  headers?: Record<string, string>;
  body?: BodyInit | null;
  rawResponse?: boolean;
  oneTimeBearer?: string;
  keepalive?: boolean;
  signal?: AbortSignal;
  timeoutMs?: number;
}

const DEFAULT_REQUEST_TIMEOUT_MS = 30_000;

function withTimeoutSignal(
  callerSignal?: AbortSignal,
  timeoutMs: number = DEFAULT_REQUEST_TIMEOUT_MS,
): { signal: AbortSignal; cleanup: () => void } {
  const controller = new AbortController();
  const onCallerAbort = () => controller.abort(callerSignal?.reason);
  if (callerSignal) {
    if (callerSignal.aborted) {
      controller.abort(callerSignal.reason);
      return { signal: controller.signal, cleanup: () => undefined };
    }
    callerSignal.addEventListener('abort', onCallerAbort, { once: true });
  }
  const timer =
    timeoutMs > 0
      ? setTimeout(() => {
          controller.abort(new DOMException('Request timed out', 'TimeoutError'));
        }, timeoutMs)
      : null;
  return {
    signal: controller.signal,
    cleanup: () => {
      if (timer !== null) clearTimeout(timer);
      if (callerSignal) callerSignal.removeEventListener('abort', onCallerAbort);
    },
  };
}

export const WEB_CLIENT_PLATFORM = 'web';
export const WEB_CLIENT_VERSION = '1.0.0';

export interface ServerVersionDriftEvent {
  reason: 'server_updated' | 'upgrade_required';
  previousVersion?: string;
  currentVersion?: string;
  previousApiLevel?: string;
  currentApiLevel?: string;
  minVersion?: string;
  platform?: string;
  downloadUrl?: string;
  message?: string;
}

export interface UnlockSignRequest {
  domain: 'approval' | 'operation' | 'config' | 'reviewer_resume' | 'system_update';
  nonce: string;
  deviceId: string;
  tokenId?: string;
  action?: string;
  argumentsDigest?: string;
  operationId?: string;
  requestDigest?: string;
  previewDigest?: string;
  baseRevision?: number;
  payloadSha256?: string;
  targetVersion?: string;
  targetSha256?: string;
  webauthnOptions?: WebAuthnRequestOptions;
}

export type DesktopUpdateChannel = 'stable' | 'preview';

export interface DesktopVerifiedUpdate {
  version: string;
  url: string;
  pub_date: string;
  notes: string;
  channel: DesktopUpdateChannel;
  verified: boolean;
}

export interface DesktopUpdateInstallResult {
  version: string;
  url: string;
  installed: boolean;
}

export type DesktopUpdateProgressPhase =
  | 'downloading'
  | 'installing'
  | 'stopping_sidecar'
  | 'restarting';

export interface DesktopUpdateProgressEvent {
  downloaded_bytes: number;
  total_bytes: number | null;
  phase: DesktopUpdateProgressPhase;
}

export interface DesktopUpdateCheckResult {
  supported: boolean;
  channel: DesktopUpdateChannel;
  update: DesktopVerifiedUpdate | null;
}

export interface RuntimeBridge {
  readonly mode: 'web' | 'tauri';
  getCsrfToken(): string | null;
  setCsrfToken(token: string | null): void;
  request<T>(path: string, options?: BridgeRequestOptions): Promise<T>;
  requestRaw(
    path: string,
    options?: BridgeRequestOptions,
  ): Promise<{ status: number; headers: Headers; text: () => Promise<string>; json: <T>() => Promise<T> }>;
  requestBinary(
    path: string,
    options?: BridgeRequestOptions,
  ): Promise<{ status: number; headers: Headers; bytes: Uint8Array }>;
  connectRealtime(listeners: RealtimeListeners): RealtimeTransport;
  signUnlockChallenge(req: UnlockSignRequest): Promise<UnlockProof>;
  notify(title: string, body: string, deepLink?: string): void;
  checkForUpdate(channel?: DesktopUpdateChannel): Promise<DesktopUpdateCheckResult>;
  installUpdate(channel?: DesktopUpdateChannel): Promise<DesktopUpdateInstallResult | null>;
  onUpdateProgress(listener: (event: DesktopUpdateProgressEvent) => void): () => void;
  onServerVersionDrift?: (listener: (event: ServerVersionDriftEvent) => void) => () => void;
  listProfiles?: () => Promise<DesktopProfile[]>;
  upsertProfile?: (input: {
    id: string;
    name: string;
    mode: 'local' | 'remote' | 'hybrid';
    base_url: string;
    workspace_path?: string;
    mesh_remote_url?: string;
    device_id?: string;
    pinned_fingerprint?: string;
  }) => Promise<DesktopProfile>;
  switchProfile?: (profileId: string) => Promise<void>;
  disconnectProfile?: (options?: { profileId?: string; clearCredentials?: boolean }) => Promise<DesktopProfile[]>;
  pairRemoteStation?: (input: {
    profile_id: string;
    base_url: string;
    setup_code: string;
    device_name: string;
    expected_fingerprint?: string;
  }) => Promise<{ profile_id: string; device_id: string; server_fingerprint: string; paired: boolean }>;
  pairRemoteStationStart?: (input: {
    profile_id: string;
    base_url: string;
    setup_code: string;
    device_name: string;
    expected_fingerprint?: string;
  }) => Promise<{
    profile_id: string;
    request_id: string;
    server_fingerprint: string;
    match_number: string;
    expires_at: string;
  }>;
  pairRemoteStationWait?: (input: {
    request_id: string;
    poll_timeout_secs?: number;
    poll_interval_ms?: number;
  }) => Promise<{ profile_id: string; device_id: string; server_fingerprint: string; paired: boolean }>;
  pairRemoteStationCancel?: (requestId: string) => Promise<void>;
  pickWorkspaceFolder?: () => Promise<string | null>;
  triggerPanicKillSwitch?: () => Promise<void>;
  getDeviceRoleConfig?: (profileId?: string) => Promise<DesktopDeviceRoleSnapshot>;
  updateDeviceRoleConfig?: (input: {
    profile_id?: string;
    device_role: 'companion' | 'executor_node' | 'standalone_mesh';
    remote_exec_enabled: boolean;
    workspaces: DesktopWorkspaceEntry[];
    primary_station_url?: string;
  }) => Promise<DesktopDeviceRoleSnapshot>;
  peekPendingCrash?: () => Promise<PendingDesktopCrash | null>;
  clearPendingCrash?: () => Promise<void>;
  getActiveProfile?: () => Promise<DesktopProfile | null>;
  getAstralPermissionStatus?: () => Promise<AstralPermissionStatus>;
  listAstralRunningApps?: () => Promise<AstralRunningApp[]>;
  openAstralPermissionSettings?: (permission: AstralPermissionKind) => Promise<void>;
  testAstralOverlayExclusion?: () => Promise<AstralOverlayExclusionResult>;
  onAstralFocusApproval?: (listener: (event: AstralFocusApprovalEvent) => void) => () => void;
  startLocalDaemon?: (input: {
    profile_id: string;
    workspace_root?: string;
    bind_address?: string;
    safe_mode?: boolean;
  }) => Promise<DesktopDaemonStatus>;
  setupLocalDaemon?: (input: {
    profile_id: string;
    device_name?: string;
  }) => Promise<DesktopSetupLocalResult>;
  getDaemonStatus?: () => Promise<DesktopDaemonStatus>;
  stopLocalDaemon?: () => Promise<DesktopDaemonStatus>;
}

const MUTATING_METHODS = new Set(['POST', 'PUT', 'PATCH', 'DELETE']);

class ServerVersionTracker {
  private lastServerVersion: string | null = null;
  private lastApiLevel: string | null = null;
  private readonly listeners = new Set<(event: ServerVersionDriftEvent) => void>();

  subscribe(listener: (event: ServerVersionDriftEvent) => void): () => void {
    this.listeners.add(listener);
    return () => {
      this.listeners.delete(listener);
    };
  }

  reset() {
    this.lastServerVersion = null;
    this.lastApiLevel = null;
  }

  observeHeaders(headers: Headers) {
    const version = headers.get('X-Aura-Server-Version')?.trim() || '';
    const apiLevel = headers.get('X-Aura-Api-Level')?.trim() || '';
    const versionChanged = Boolean(version && this.lastServerVersion && version !== this.lastServerVersion);
    const apiLevelChanged = Boolean(apiLevel && this.lastApiLevel && apiLevel !== this.lastApiLevel);
    if (versionChanged || apiLevelChanged) {
      const event: ServerVersionDriftEvent = {
        reason: 'server_updated',
        previousVersion: this.lastServerVersion || undefined,
        currentVersion: version || this.lastServerVersion || undefined,
        previousApiLevel: this.lastApiLevel || undefined,
        currentApiLevel: apiLevel || this.lastApiLevel || undefined,
        message: 'Aura Server has updated. Reload to load the matching workspace.',
      };
      if (version) this.lastServerVersion = version;
      if (apiLevel) this.lastApiLevel = apiLevel;
      this.emit(event);
      return;
    }
    if (version && !this.lastServerVersion) {
      this.lastServerVersion = version;
    }
    if (apiLevel && !this.lastApiLevel) {
      this.lastApiLevel = apiLevel;
    }
  }

  observeUpgradeRequired(err: AuraApiError) {
    if (err.status !== 426) return;
    const details = err.details || {};
    this.emit({
      reason: 'upgrade_required',
      minVersion: typeof details.min_version === 'string' ? details.min_version : undefined,
      currentVersion: typeof details.current_version === 'string' ? details.current_version : undefined,
      platform: typeof details.platform === 'string' ? details.platform : undefined,
      downloadUrl: typeof details.download_url === 'string' ? details.download_url : undefined,
      message: err.message,
    });
  }

  private emit(event: ServerVersionDriftEvent) {
    for (const listener of this.listeners) {
      listener(event);
    }
  }
}

export class WebRuntimeBridge implements RuntimeBridge {
  readonly mode = 'web' as const;
  private csrfToken: string | null = null;
  private readonly versionTracker = new ServerVersionTracker();

  getCsrfToken(): string | null {
    return this.csrfToken;
  }

  setCsrfToken(token: string | null) {
    this.csrfToken = token;
  }

  onServerVersionDrift(listener: (event: ServerVersionDriftEvent) => void): () => void {
    return this.versionTracker.subscribe(listener);
  }

  async requestRaw(
    path: string,
    options: BridgeRequestOptions = {},
  ): Promise<{ status: number; headers: Headers; text: () => Promise<string>; json: <T>() => Promise<T> }> {
    const method = (options.method || 'GET').toUpperCase();
    const headers = new Headers(options.headers);
    headers.set('X-Aura-Client-Platform', WEB_CLIENT_PLATFORM);
    headers.set('X-Aura-Client-Version', WEB_CLIENT_VERSION);
    if (options.oneTimeBearer) {
      headers.set('Authorization', `Bearer ${options.oneTimeBearer}`);
    }
    if (MUTATING_METHODS.has(method) && this.csrfToken && !options.oneTimeBearer) {
      headers.set('X-Aura-CSRF', this.csrfToken);
    }
    if (options.body && typeof options.body === 'string' && !headers.has('Content-Type')) {
      headers.set('Content-Type', 'application/json');
    }
    const { signal, cleanup } = withTimeoutSignal(options.signal, options.timeoutMs);
    try {
      const resp = await fetch(path, {
        method,
        headers,
        body: options.body ?? undefined,
        credentials: 'include',
        keepalive: options.keepalive,
        signal,
      });
      this.versionTracker.observeHeaders(resp.headers);
      return {
        status: resp.status,
        headers: resp.headers,
        text: () => resp.text(),
        json: <T>() => resp.json() as Promise<T>,
      };
    } finally {
      cleanup();
    }
  }

  async requestBinary(
    path: string,
    options: BridgeRequestOptions = {},
  ): Promise<{ status: number; headers: Headers; bytes: Uint8Array }> {
    const method = (options.method || 'GET').toUpperCase();
    const headers = new Headers(options.headers);
    headers.set('X-Aura-Client-Platform', WEB_CLIENT_PLATFORM);
    headers.set('X-Aura-Client-Version', WEB_CLIENT_VERSION);
    if (options.oneTimeBearer) {
      headers.set('Authorization', `Bearer ${options.oneTimeBearer}`);
    }
    if (MUTATING_METHODS.has(method) && this.csrfToken && !options.oneTimeBearer) {
      headers.set('X-Aura-CSRF', this.csrfToken);
    }
    const { signal, cleanup } = withTimeoutSignal(options.signal, options.timeoutMs);
    try {
      const resp = await fetch(path, {
        method,
        headers,
        body: options.body ?? undefined,
        credentials: 'include',
        keepalive: options.keepalive,
        signal,
      });
      this.versionTracker.observeHeaders(resp.headers);
      const buf = await resp.arrayBuffer();
      return {
        status: resp.status,
        headers: resp.headers,
        bytes: new Uint8Array(buf),
      };
    } finally {
      cleanup();
    }
  }

  async request<T>(path: string, options: BridgeRequestOptions = {}): Promise<T> {
    const resp = await this.requestRaw(path, options);
    if (resp.status < 200 || resp.status >= 300) {
      const err = await parseApiErrorResponse(resp);
      if (err.status === 426) {
        this.versionTracker.observeUpgradeRequired(err);
      }
      if (err.status >= 500) {
        reportApiFailure({ path, status: err.status, code: err.code, message: err.message });
      }
      throw err;
    }
    if (resp.status === 204) {
      return undefined as T;
    }
    return resp.json<T>();
  }

  connectRealtime(listeners: RealtimeListeners): RealtimeTransport {
    return new WebSocketRealtimeClient(listeners);
  }

  async signUnlockChallenge(req: UnlockSignRequest): Promise<UnlockProof> {
    if (req.webauthnOptions && isWebAuthnSupported()) {
      return getWebAuthnUnlockProof(req.nonce, req.webauthnOptions);
    }
    if (req.domain === 'config') {
      const msg = buildConfigApplyMessage({
        deviceId: req.deviceId,
        nonce: req.nonce,
        baseRevision: req.baseRevision ?? 0,
        payloadSha256: req.payloadSha256 || '',
      });
      const sig = await signPayloadP256(msg);
      const proof: ConfigUnlockProof = {
        nonce: req.nonce,
        sig_format: sig.sig_format,
        signature: sig.signature_b64,
      };
      return proof;
    }
    if (req.domain === 'system_update') {
      const action = req.action === 'rollback' ? 'rollback' : 'apply';
      const msg = buildSystemUpdateMessage({
        deviceId: req.deviceId,
        nonce: req.nonce,
        action,
        targetVersion: req.targetVersion || '',
        targetSha256: req.targetSha256 || '',
      });
      const sig = await signPayloadP256(msg);
      const proof: ConfigUnlockProof = {
        nonce: req.nonce,
        sig_format: sig.sig_format,
        signature: sig.signature_b64,
      };
      return proof;
    }
    let message: Uint8Array;
    if (req.domain === 'approval') {
      message = buildApprovalUnlockMessage({
        tokenId: req.tokenId || '',
        deviceId: req.deviceId,
        argumentsDigest: req.argumentsDigest || '',
        previewDigest: req.previewDigest || '',
        nonce: req.nonce,
        action: req.action || 'approve',
      });
    } else if (req.domain === 'operation') {
      message = buildOperationUnlockMessage({
        operationId: req.operationId || '',
        deviceId: req.deviceId,
        requestDigest: req.requestDigest || '',
        previewDigest: req.previewDigest || '',
        nonce: req.nonce,
      });
    } else {
      message = buildReviewerResumeMessage(req.deviceId, req.nonce);
    }
    const sig = await signPayloadP256(message);
    const proof: ApprovalUnlockProof = {
      nonce: req.nonce,
      sig_format: sig.sig_format,
      signature_b64: sig.signature_b64,
    };
    return proof;
  }

  notify(title: string, body: string) {
    if (typeof Notification !== 'undefined' && Notification.permission === 'granted') {
      new Notification(title, { body });
    }
  }

  async checkForUpdate(channel: DesktopUpdateChannel = 'stable'): Promise<DesktopUpdateCheckResult> {
    return { supported: false, channel, update: null };
  }

  async installUpdate(_channel: DesktopUpdateChannel = 'stable'): Promise<DesktopUpdateInstallResult | null> {
    return null;
  }

  onUpdateProgress(_listener: (event: DesktopUpdateProgressEvent) => void): () => void {
    return () => undefined;
  }
}

interface TauriEventAPI {
  listen?: <T>(event: string, handler: (event: { payload: T }) => void) => Promise<() => void>;
}

interface TauriInternals {
  invoke: <T>(cmd: string, args?: Record<string, unknown>) => Promise<T>;
  transformCallback?: (callback: (payload: unknown) => void, once?: boolean) => number;
}

interface ProfilesSnapshot {
  active_profile_id: string | null;
  profiles: DesktopProfile[];
}

function getTauriInternals(): TauriInternals | null {
  if (typeof window === 'undefined') return null;
  const win = window as unknown as { __TAURI_INTERNALS__?: TauriInternals };
  return win.__TAURI_INTERNALS__ || null;
}

function getTauriEventApi(): TauriEventAPI | null {
  if (typeof window === 'undefined') return null;
  const win = window as unknown as { __TAURI__?: { event?: TauriEventAPI } };
  return win.__TAURI__?.event || null;
}

export class TauriRuntimeBridge implements RuntimeBridge {
  readonly mode = 'tauri' as const;
  private readonly internals: TauriInternals;
  private csrfToken: string | null = null;
  private activeProfileId: string | null = null;
  private readonly versionTracker = new ServerVersionTracker();

  constructor(internals: TauriInternals) {
    this.internals = internals;
  }

  onServerVersionDrift(listener: (event: ServerVersionDriftEvent) => void): () => void {
    return this.versionTracker.subscribe(listener);
  }

  getCsrfToken(): string | null {
    return this.csrfToken;
  }

  setCsrfToken(token: string | null) {
    this.csrfToken = token;
  }

  private async invoke<T>(cmd: string, args?: Record<string, unknown>): Promise<T> {
    try {
      return await this.internals.invoke<T>(cmd, args);
    } catch (err) {
      throw normalizeDesktopInvokeError(err);
    }
  }

  private async resolveActiveProfileId(): Promise<string> {
    if (this.activeProfileId) return this.activeProfileId;
    const snap = await this.invoke<ProfilesSnapshot>('profiles_list');
    const resolved = snap?.active_profile_id || snap?.profiles?.[0]?.id || 'default';
    this.activeProfileId = resolved;
    return resolved;
  }

  async requestRaw(
    path: string,
    options: BridgeRequestOptions = {},
  ): Promise<{ status: number; headers: Headers; text: () => Promise<string>; json: <T>() => Promise<T> }> {
    if (options.signal?.aborted) {
      throw new DOMException('Request aborted', 'AbortError');
    }
    const profileId = await this.resolveActiveProfileId();
    const method = (options.method || 'GET').toUpperCase();
    let body: string | null = null;
    let bodyBase64: string | null = null;
    if (typeof options.body === 'string') {
      body = options.body;
    } else if (options.body instanceof Uint8Array) {
      bodyBase64 = bytesToBase64(options.body);
    } else if (options.body instanceof ArrayBuffer) {
      bodyBase64 = bytesToBase64(options.body);
    } else if (ArrayBuffer.isView(options.body)) {
      bodyBase64 = bytesToBase64(
        new Uint8Array(options.body.buffer, options.body.byteOffset, options.body.byteLength),
      );
    }
    const requestId = options.signal ? `req_${generateRandomHex(8)}` : undefined;
    const onAbort = () => {
      if (requestId) {
        void this.invoke<boolean>('api_request_cancel', { requestId }).catch(() => undefined);
      }
    };
    if (options.signal) {
      options.signal.addEventListener('abort', onAbort, { once: true });
    }
    try {
      const res = await this.invoke<{
        status: number;
        headers?: Record<string, string>;
        body: string;
      }>('api_request', {
        input: {
          profile_id: profileId,
          method,
          path,
          headers: options.headers || {},
          body,
          body_base64: bodyBase64,
          ...(typeof options.timeoutMs === 'number' && options.timeoutMs > 0
            ? { timeout_ms: options.timeoutMs }
            : {}),
          ...(requestId ? { request_id: requestId } : {}),
        },
      });
      const headers = new Headers(res.headers || {});
      return {
        status: res.status,
        headers,
        text: async () => res.body,
        json: async <T>() => JSON.parse(res.body) as T,
      };
    } catch (err) {
      if (options.signal?.aborted) {
        throw new DOMException('Request aborted', 'AbortError');
      }
      throw err;
    } finally {
      if (options.signal) {
        options.signal.removeEventListener('abort', onAbort);
      }
    }
  }

  async requestBinary(
    path: string,
    options: BridgeRequestOptions = {},
  ): Promise<{ status: number; headers: Headers; bytes: Uint8Array }> {
    const profileId = await this.resolveActiveProfileId();
    const method = (options.method || 'GET').toUpperCase();
    let body: string | null = null;
    let bodyBase64: string | null = null;
    if (typeof options.body === 'string') {
      body = options.body;
    } else if (options.body instanceof Uint8Array) {
      bodyBase64 = bytesToBase64(options.body);
    } else if (options.body instanceof ArrayBuffer) {
      bodyBase64 = bytesToBase64(options.body);
    } else if (ArrayBuffer.isView(options.body)) {
      bodyBase64 = bytesToBase64(
        new Uint8Array(options.body.buffer, options.body.byteOffset, options.body.byteLength),
      );
    }
    const res = await this.invoke<{
      status: number;
      headers?: Record<string, string>;
      body?: string;
      body_base64?: string;
    }>('api_request', {
      input: {
        profile_id: profileId,
        method,
        path,
        headers: options.headers || {},
        body,
        body_base64: bodyBase64,
        response_encoding: 'base64',
      },
    });
    const headers = new Headers(res.headers || {});
    const bytes =
      typeof res.body_base64 === 'string'
        ? base64ToBytes(res.body_base64)
        : new TextEncoder().encode(res.body || '');
    return {
      status: res.status,
      headers,
      bytes,
    };
  }

  async request<T>(path: string, options: BridgeRequestOptions = {}): Promise<T> {
    const resp = await this.requestRaw(path, options);
    if (resp.status < 200 || resp.status >= 300) {
      const err = await parseApiErrorResponse(resp);
      if (err.status === 426) {
        this.versionTracker.observeUpgradeRequired(err);
      }
      if (err.status >= 500) {
        reportApiFailure({ path, status: err.status, code: err.code, message: err.message });
      }
      throw err;
    }
    if (resp.status === 204) {
      return undefined as T;
    }
    return resp.json<T>();
  }

  connectRealtime(listeners: RealtimeListeners): RealtimeTransport {
    const connectionId = `ws_${generateRandomHex(8)}`;
    let closed = false;
    let hubEpoch = '';
    let lastWSSeq = 0;
    let retryAttempt = 0;
    let retryTimer: ReturnType<typeof setTimeout> | null = null;
    let connectSeq = 0;
    const unlisteners: Array<() => void> = [];

    const clearRetryTimer = () => {
      if (retryTimer !== null) {
        clearTimeout(retryTimer);
        retryTimer = null;
      }
    };

    const registerUnlisten = (unlisten: () => void) => {
      if (closed) {
        unlisten();
      } else {
        unlisteners.push(unlisten);
      }
    };

    const buildRealtimePath = () => {
      const params = new URLSearchParams();
      if (hubEpoch) params.set('hub_epoch', hubEpoch);
      if (lastWSSeq > 0) params.set('last_ws_seq', String(lastWSSeq));
      const query = params.toString();
      return `/v1/app/realtime${query ? `?${query}` : ''}`;
    };

    const connect = async () => {
      if (closed) return;
      const attemptSeq = ++connectSeq;
      listeners.onStatusChange?.(retryAttempt > 0 ? 'reconnecting' : 'connecting');
      let didConnect = false;
      try {
        const profileId = await this.resolveActiveProfileId();
        if (closed || attemptSeq !== connectSeq) return;
        await this.invoke<void>('ws_connect', {
          connectionId,
          profileId,
          path: buildRealtimePath(),
        });
        didConnect = true;
      } catch {
        if (closed || attemptSeq !== connectSeq) return;
        scheduleReconnect();
        return;
      }
      if (closed) {
        if (didConnect) {
          void this.invoke('ws_close', { connectionId }).catch(() => undefined);
        }
        return;
      }
      if (attemptSeq !== connectSeq) return;
      retryAttempt = 0;
      listeners.onStatusChange?.('connected');
    };

    const scheduleReconnect = () => {
      if (closed || retryTimer !== null) return;
      retryAttempt += 1;
      const delayMs = Math.min(15000, 400 * Math.pow(2, Math.min(retryAttempt, 5)));
      listeners.onStatusChange?.('reconnecting');
      retryTimer = setTimeout(() => {
        retryTimer = null;
        void connect();
      }, delayMs);
    };

    const handleTextPayload = (payload: { connection_id?: string; text?: string } | string) => {
      const text = typeof payload === 'string' ? payload : payload.text || '';
      if (typeof payload !== 'string' && payload.connection_id && payload.connection_id !== connectionId) return;
      try {
        const frame = JSON.parse(text) as HubFrame;
        if (frame.hub_epoch) {
          if (hubEpoch && frame.hub_epoch !== hubEpoch) {
            lastWSSeq = 0;
          }
          hubEpoch = frame.hub_epoch;
        }
        if (typeof frame.ws_seq === 'number' && frame.ws_seq > lastWSSeq) {
          lastWSSeq = frame.ws_seq;
        }
        if (frame.type === 'sync.required') listeners.onSyncRequired?.(frame);
        listeners.onFrame(frame);
      } catch {
        return;
      }
    };

    const handleBinaryPayload = (payload: { connection_id?: string; bytes?: number[] } | number[]) => {
      const rawBytes = Array.isArray(payload) ? payload : payload.bytes || [];
      if (!Array.isArray(payload) && payload.connection_id && payload.connection_id !== connectionId) return;
      const decoded = decodeBinaryAudioFrame(new Uint8Array(rawBytes));
      if (decoded && decoded.tag === AUDIO_TAG_OUT) {
        listeners.onAudio?.(decoded);
      }
    };

    const handleClosedPayload = (payload: { connection_id?: string; reason?: string }) => {
      if (payload.connection_id && payload.connection_id !== connectionId) return;
      if (closed) return;
      if (
        payload.reason === 'device_revoked' ||
        payload.reason === 'device_session_ended' ||
        payload.reason === 'web_session_ended'
      ) {
        closed = true;
        clearRetryTimer();
        listeners.onStatusChange?.('revoked', payload.reason);
        return;
      }
      if (payload.reason === 'too_many_sockets' || payload.reason === '4008') {
        closed = true;
        clearRetryTimer();
        listeners.onStatusChange?.('closed');
        return;
      }
      scheduleReconnect();
    };

    const tauriEvents = getTauriEventApi();
    if (tauriEvents?.listen) {
      void tauriEvents
        .listen<{ connection_id: string; text: string }>('aura://ws-text', (e) => handleTextPayload(e.payload))
        .then(registerUnlisten);
      void tauriEvents
        .listen<{ connection_id: string; bytes: number[] }>('aura://ws-binary', (e) => handleBinaryPayload(e.payload))
        .then(registerUnlisten);
      void tauriEvents
        .listen<{ connection_id: string; reason: string }>('aura://ws-closed', (e) => handleClosedPayload(e.payload))
        .then(registerUnlisten);
    } else if (typeof this.internals.transformCallback === 'function') {
      const registerNative = <T,>(event: string, fn: (payload: T) => void) => {
        const handlerId = this.internals.transformCallback!((evt) => {
          const wrapped = evt as { payload?: T };
          fn(wrapped?.payload !== undefined ? wrapped.payload : (evt as T));
        }, false);
        void this.invoke<number>('plugin:event|listen', { event, target: { kind: 'Any' }, handler: handlerId })
          .then((eventId) => {
            registerUnlisten(() => {
              void this.invoke('plugin:event|unlisten', { event, eventId }).catch(() => undefined);
            });
          })
          .catch(() => undefined);
      };
      registerNative<{ connection_id: string; text: string }>('aura://ws-text', handleTextPayload);
      registerNative<{ connection_id: string; bytes: number[] }>('aura://ws-binary', handleBinaryPayload);
      registerNative<{ connection_id: string; reason: string }>('aura://ws-closed', handleClosedPayload);
    }

    const onDomText = (evt: Event) => handleTextPayload((evt as CustomEvent<{ connection_id?: string; text?: string } | string>).detail);
    const onDomBinary = (evt: Event) => handleBinaryPayload((evt as CustomEvent<{ connection_id?: string; bytes?: number[] } | number[]>).detail);
    const onDomClosed = (evt: Event) => handleClosedPayload((evt as CustomEvent<{ connection_id?: string; reason?: string }>).detail || {});
    window.addEventListener('aura://ws-text', onDomText);
    window.addEventListener('aura://ws-binary', onDomBinary);
    window.addEventListener('aura://ws-closed', onDomClosed);
    unlisteners.push(() => {
      window.removeEventListener('aura://ws-text', onDomText);
      window.removeEventListener('aura://ws-binary', onDomBinary);
      window.removeEventListener('aura://ws-closed', onDomClosed);
    });

    void connect();

    return {
      sendFrame: (frame) => {
        void this.invoke('ws_send_text', { connectionId, text: JSON.stringify(frame) }).catch(() => undefined);
      },
      sendBinary: (data) => {
        void this.invoke('ws_send_binary', { connectionId, bytes: Array.from(data) }).catch(() => undefined);
      },
      close: () => {
        closed = true;
        clearRetryTimer();
        for (const unlisten of unlisteners) {
          unlisten();
        }
        unlisteners.length = 0;
        void this.invoke('ws_close', { connectionId }).catch(() => undefined);
        listeners.onStatusChange?.('closed');
      },
      getResumeState: () => ({ hubEpoch, lastWSSeq }),
    };
  }

  async signUnlockChallenge(req: UnlockSignRequest): Promise<UnlockProof> {
    const profileId = await this.resolveActiveProfileId();
    let challenge: Record<string, unknown>;
    if (req.domain === 'config') {
      challenge = {
        domain: 'aura-config-apply-v1',
        device_id: req.deviceId,
        nonce: req.nonce,
        base_revision: req.baseRevision ?? 0,
        payload_sha256: req.payloadSha256 || '',
      };
    } else if (req.domain === 'operation') {
      challenge = {
        domain: 'aura-operation-unlock-v1',
        operation_id: req.operationId || '',
        device_id: req.deviceId,
        request_digest: req.requestDigest || '',
        preview_digest: req.previewDigest || '',
        nonce: req.nonce,
      };
    } else if (req.domain === 'system_update') {
      challenge = {
        domain: 'aura-system-update-v1',
        device_id: req.deviceId,
        nonce: req.nonce,
        action: req.action === 'rollback' ? 'rollback' : 'apply',
        target_version: req.targetVersion || '',
        target_sha256: (req.targetSha256 || '').trim().toLowerCase(),
      };
    } else if (req.domain === 'reviewer_resume') {
      challenge = {
        domain: 'aura-reviewer-resume-v1',
        device_id: req.deviceId,
        nonce: req.nonce,
      };
    } else {
      challenge = {
        domain: 'aura-approval-unlock-v1',
        token_id: req.tokenId || '',
        device_id: req.deviceId,
        arguments_digest: req.argumentsDigest || '',
        preview_digest: req.previewDigest || '',
        nonce: req.nonce,
        action: req.action || 'approve',
      };
    }
    const sig = await this.invoke<{ nonce: string; sig_format: string; signature_b64: string }>(
      'sign_unlock_challenge',
      { profileId, challenge },
    );
    if (req.domain === 'config' || req.domain === 'system_update') {
      const configProof: ConfigUnlockProof = {
        nonce: sig.nonce,
        sig_format: sig.sig_format,
        signature: sig.signature_b64,
      };
      return configProof;
    }
    const approvalProof: ApprovalUnlockProof = {
      nonce: sig.nonce,
      sig_format: sig.sig_format,
      signature_b64: sig.signature_b64,
    };
    return approvalProof;
  }

  notify(title: string, body: string, deepLink?: string) {
    void this.invoke('notify_operator', {
      request: { title, body, deep_link_route: deepLink || '/' },
    }).catch(() => undefined);
  }

  listProfiles = async (): Promise<DesktopProfile[]> => {
    const snap = await this.invoke<ProfilesSnapshot>('profiles_list');
    this.activeProfileId = snap.active_profile_id || snap.profiles?.[0]?.id || null;
    return snap.profiles || [];
  };

  upsertProfile = async (input: {
    id: string;
    name: string;
    mode: 'local' | 'remote' | 'hybrid';
    base_url: string;
    workspace_path?: string;
    mesh_remote_url?: string;
    device_id?: string;
    pinned_fingerprint?: string;
  }): Promise<DesktopProfile> => {
    return this.invoke<DesktopProfile>('profile_upsert', { input });
  };

  switchProfile = async (profileId: string): Promise<void> => {
    await this.invoke('profile_switch', { profileId });
    this.activeProfileId = profileId;
    this.versionTracker.reset();
  };

  disconnectProfile = async (options?: {
    profileId?: string;
    clearCredentials?: boolean;
  }): Promise<DesktopProfile[]> => {
    const profileId = options?.profileId || (await this.resolveActiveProfileId());
    const snap = await this.invoke<ProfilesSnapshot>('profile_disconnect', {
      profileId,
      clearCredentials: Boolean(options?.clearCredentials),
    });
    this.activeProfileId = snap?.active_profile_id || snap?.profiles?.[0]?.id || null;
    this.versionTracker.reset();
    return snap?.profiles || [];
  };

  pairRemoteStation = async (input: {
    profile_id: string;
    base_url: string;
    setup_code: string;
    device_name: string;
    expected_fingerprint?: string;
  }): Promise<{ profile_id: string; device_id: string; server_fingerprint: string; paired: boolean }> => {
    return this.invoke<{
      profile_id: string;
      device_id: string;
      server_fingerprint: string;
      paired: boolean;
    }>('keychain_pair_remote', { request: input });
  };

  pairRemoteStationStart = async (input: {
    profile_id: string;
    base_url: string;
    setup_code: string;
    device_name: string;
    expected_fingerprint?: string;
  }): Promise<{
    profile_id: string;
    request_id: string;
    server_fingerprint: string;
    match_number: string;
    expires_at: string;
  }> => {
    return this.invoke<{
      profile_id: string;
      request_id: string;
      server_fingerprint: string;
      match_number: string;
      expires_at: string;
    }>('keychain_pair_remote_start', { request: input });
  };

  pairRemoteStationWait = async (input: {
    request_id: string;
    poll_timeout_secs?: number;
    poll_interval_ms?: number;
  }): Promise<{ profile_id: string; device_id: string; server_fingerprint: string; paired: boolean }> => {
    return this.invoke<{
      profile_id: string;
      device_id: string;
      server_fingerprint: string;
      paired: boolean;
    }>('keychain_pair_remote_wait', { request: input });
  };

  pairRemoteStationCancel = async (requestId: string): Promise<void> => {
    await this.invoke<void>('keychain_pair_remote_cancel', { requestId });
  };

  pickWorkspaceFolder = () => this.invoke<string | null>('workspace_pick_folder');

  startLocalDaemon = async (input: {
    profile_id: string;
    workspace_root?: string;
    bind_address?: string;
    safe_mode?: boolean;
  }): Promise<DesktopDaemonStatus> => {
    const req: Record<string, unknown> = {
      profile_id: input.profile_id,
      ...(input.workspace_root ? { workspace_root: input.workspace_root } : {}),
      ...(input.bind_address ? { bind_address: input.bind_address } : {}),
      ...(input.safe_mode !== undefined ? { safe_mode: input.safe_mode } : {}),
    };
    return this.invoke<DesktopDaemonStatus>('daemon_start', { request: req });
  };

  setupLocalDaemon = async (input: {
    profile_id: string;
    device_name?: string;
  }): Promise<DesktopSetupLocalResult> => {
    return this.invoke<DesktopSetupLocalResult>('daemon_setup_local', {
      profileId: input.profile_id,
      deviceName: input.device_name ?? 'Aura Desktop',
    });
  };

  getDaemonStatus = () => this.invoke<DesktopDaemonStatus>('daemon_status');

  stopLocalDaemon = () => this.invoke<DesktopDaemonStatus>('daemon_stop');

  peekPendingCrash = () => this.invoke<PendingDesktopCrash | null>('diagnostics_peek_pending_crash');

  clearPendingCrash = () => this.invoke<void>('diagnostics_clear_pending_crash');

  getActiveProfile = async (): Promise<DesktopProfile | null> => {
    const snap = await this.invoke<ProfilesSnapshot>('profiles_list');
    const profiles = snap?.profiles || [];
    if (snap?.active_profile_id) {
      const matched = profiles.find((p) => p.id === snap.active_profile_id);
      if (matched) return matched;
    }
    return profiles[0] || null;
  };

  getAstralPermissionStatus = () =>
    this.invoke<AstralPermissionStatus>('astral_get_permission_status');

  listAstralRunningApps = () =>
    this.invoke<AstralRunningApp[]>('astral_list_running_apps');

  openAstralPermissionSettings = (permission: AstralPermissionKind) =>
    this.invoke<void>('astral_open_permission_settings', { permission });

  testAstralOverlayExclusion = () =>
    this.invoke<AstralOverlayExclusionResult>('astral_test_overlay_exclusion');

  onAstralFocusApproval = (listener: (event: AstralFocusApprovalEvent) => void): (() => void) => {
    let disposed = false;
    const unlisteners: Array<() => void> = [];

    const registerUnlisten = (unlisten: () => void) => {
      if (disposed) {
        unlisten();
      } else {
        unlisteners.push(unlisten);
      }
    };

    const dispatch = (payload: Partial<AstralFocusApprovalEvent> | null | undefined) => {
      if (disposed || !payload || typeof payload.session_id !== 'string') {
        return;
      }
      listener({
        session_id: payload.session_id,
        action: typeof payload.action === 'string' ? payload.action : 'focus_approval',
        approval_id: typeof payload.approval_id === 'string' ? payload.approval_id : undefined,
      });
    };

    const tauriEvents = getTauriEventApi();
    if (tauriEvents?.listen) {
      void tauriEvents
        .listen<AstralFocusApprovalEvent>('aura://astral-focus-approval', (e) => dispatch(e.payload))
        .then(registerUnlisten)
        .catch(() => undefined);
    } else if (typeof this.internals.transformCallback === 'function') {
      const handlerId = this.internals.transformCallback((evt) => {
        const wrapped = evt as { payload?: AstralFocusApprovalEvent };
        dispatch(wrapped?.payload !== undefined ? wrapped.payload : (evt as AstralFocusApprovalEvent));
      }, false);
      void this.invoke<number>('plugin:event|listen', {
        event: 'aura://astral-focus-approval',
        target: { kind: 'Any' },
        handler: handlerId,
      })
        .then((eventId) => {
          registerUnlisten(() => {
            void this.invoke('plugin:event|unlisten', {
              event: 'aura://astral-focus-approval',
              eventId,
            }).catch(() => undefined);
          });
        })
        .catch(() => undefined);
    }

    if (typeof window !== 'undefined') {
      const onDomFocus = (evt: Event) => {
        dispatch((evt as CustomEvent<AstralFocusApprovalEvent>).detail);
      };
      window.addEventListener('aura://astral-focus-approval', onDomFocus);
      unlisteners.push(() => {
        window.removeEventListener('aura://astral-focus-approval', onDomFocus);
      });
    }

    return () => {
      disposed = true;
      for (const unlisten of unlisteners) {
        unlisten();
      }
      unlisteners.length = 0;
    };
  };

  triggerPanicKillSwitch = async (): Promise<void> => {
    await this.invoke('panic_kill_switch', {
      request: { reason: 'operator_panic', stop_local_daemon: false },
    });
  };

  getDeviceRoleConfig = async (profileId?: string): Promise<DesktopDeviceRoleSnapshot> => {
    const resolved = profileId || (await this.resolveActiveProfileId());
    return this.invoke<DesktopDeviceRoleSnapshot>('device_role_get', { profileId: resolved });
  };

  updateDeviceRoleConfig = async (input: {
    profile_id?: string;
    device_role: 'companion' | 'executor_node' | 'standalone_mesh';
    remote_exec_enabled: boolean;
    workspaces: DesktopWorkspaceEntry[];
    primary_station_url?: string;
  }): Promise<DesktopDeviceRoleSnapshot> => {
    const resolved = input.profile_id || (await this.resolveActiveProfileId());
    return this.invoke<DesktopDeviceRoleSnapshot>('device_role_update', {
      input: { ...input, profile_id: resolved },
    });
  };

  checkForUpdate = async (channel: DesktopUpdateChannel = 'stable'): Promise<DesktopUpdateCheckResult> => {
    const update = await this.invoke<DesktopVerifiedUpdate | null>('updater_check', { channel });
    return {
      supported: true,
      channel,
      update: update ? { ...update, channel: update.channel || channel } : null,
    };
  };

  installUpdate = async (channel?: DesktopUpdateChannel): Promise<DesktopUpdateInstallResult | null> => {
    const args: Record<string, unknown> = { confirmedByOperator: true };
    if (channel) {
      args.channel = channel;
    }
    return this.invoke<DesktopUpdateInstallResult>('updater_install', args);
  };

  onUpdateProgress = (listener: (event: DesktopUpdateProgressEvent) => void): (() => void) => {
    let disposed = false;
    const unlisteners: Array<() => void> = [];

    const registerUnlisten = (unlisten: () => void) => {
      if (disposed) {
        unlisten();
      } else {
        unlisteners.push(unlisten);
      }
    };

    const dispatch = (payload: Partial<DesktopUpdateProgressEvent> | null | undefined) => {
      if (disposed || !payload || typeof payload.phase !== 'string') {
        return;
      }
      const downloaded = typeof payload.downloaded_bytes === 'number' ? payload.downloaded_bytes : 0;
      const total = typeof payload.total_bytes === 'number' ? payload.total_bytes : null;
      listener({
        downloaded_bytes: downloaded,
        total_bytes: total,
        phase: payload.phase as DesktopUpdateProgressPhase,
      });
    };

    const tauriEvents = getTauriEventApi();
    if (tauriEvents?.listen) {
      void tauriEvents
        .listen<DesktopUpdateProgressEvent>('aura://update-progress', (e) => dispatch(e.payload))
        .then(registerUnlisten)
        .catch(() => undefined);
    } else if (typeof this.internals.transformCallback === 'function') {
      const handlerId = this.internals.transformCallback((evt) => {
        const wrapped = evt as { payload?: DesktopUpdateProgressEvent };
        dispatch(wrapped?.payload !== undefined ? wrapped.payload : (evt as DesktopUpdateProgressEvent));
      }, false);
      void this.invoke<number>('plugin:event|listen', {
        event: 'aura://update-progress',
        target: { kind: 'Any' },
        handler: handlerId,
      })
        .then((eventId) => {
          registerUnlisten(() => {
            void this.invoke('plugin:event|unlisten', {
              event: 'aura://update-progress',
              eventId,
            }).catch(() => undefined);
          });
        })
        .catch(() => undefined);
    }

    if (typeof window !== 'undefined') {
      const onDomProgress = (evt: Event) => {
        dispatch((evt as CustomEvent<DesktopUpdateProgressEvent>).detail);
      };
      window.addEventListener('aura://update-progress', onDomProgress);
      unlisteners.push(() => {
        window.removeEventListener('aura://update-progress', onDomProgress);
      });
    }

    return () => {
      disposed = true;
      for (const unlisten of unlisteners) {
        unlisten();
      }
      unlisteners.length = 0;
    };
  };
}

export function createRuntimeBridge(): RuntimeBridge {
  const tauri = getTauriInternals();
  if (tauri) {
    return new TauriRuntimeBridge(tauri);
  }
  return new WebRuntimeBridge();
}

export const platformBridge: RuntimeBridge = createRuntimeBridge();
