import { vi } from 'vitest';
import type {
  AstralFocusApprovalEvent,
  AstralOverlayExclusionResult,
  AstralPermissionKind,
  AstralPermissionStatus,
  AstralRunningApp,
  DesktopDaemonStatus,
  DesktopProfile,
  DesktopSetupLocalResult,
  HubFrame,
  UnlockProof,
} from '../api/types';
import {
  AuraApiError,
  type BridgeRequestOptions,
  type DesktopUpdateChannel,
  type DesktopUpdateCheckResult,
  type DesktopUpdateInstallResult,
  type DesktopUpdateProgressEvent,
  type RuntimeBridge,
  type UnlockSignRequest,
} from '../platform/bridge';
import type { BinaryAudioFrame, RealtimeListeners, RealtimeTransport } from '../platform/ws';

export interface MockCall {
  path: string;
  method: string;
  headers: Record<string, string>;
  body: unknown;
  keepalive?: boolean;
  timeoutMs?: number;
  signal?: AbortSignal;
}

export class MockRuntimeBridge implements RuntimeBridge {
  readonly mode: 'web' | 'tauri';
  private csrfToken: string | null = 'csrf_test_token';
  readonly calls: MockCall[] = [];
  readonly sentFrames: Array<Omit<HubFrame, 'ws_seq' | 'hub_epoch'>> = [];
  readonly sentBinary: Uint8Array[] = [];
  listeners: RealtimeListeners | null = null;
  private markSubscribed!: () => void;
  readonly subscribed = new Promise<void>((resolve) => {
    this.markSubscribed = resolve;
  });
  pickWorkspaceFolder?: () => Promise<string | null>;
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
  getActiveProfile?: () => Promise<DesktopProfile | null>;
  getAstralPermissionStatus?: () => Promise<AstralPermissionStatus>;
  listAstralRunningApps?: () => Promise<AstralRunningApp[]>;
  openAstralPermissionSettings?: (permission: AstralPermissionKind) => Promise<void>;
  testAstralOverlayExclusion?: () => Promise<AstralOverlayExclusionResult>;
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
  private readonly astralFocusListeners = new Set<(event: AstralFocusApprovalEvent) => void>();
  private readonly updateProgressListeners = new Set<(event: DesktopUpdateProgressEvent) => void>();
  private readonly checkForUpdateImpl?: (channel: DesktopUpdateChannel) => Promise<DesktopUpdateCheckResult>;
  private readonly installUpdateImpl?: (channel?: DesktopUpdateChannel) => Promise<DesktopUpdateInstallResult | null>;
  private readonly routes: (
    path: string,
    method: string,
    body: unknown,
    headers: Record<string, string>,
    options?: BridgeRequestOptions,
  ) => unknown;

  constructor(
    routes: (
      path: string,
      method: string,
      body: unknown,
      headers: Record<string, string>,
      options?: BridgeRequestOptions,
    ) => unknown,
    opts?: {
      mode?: 'web' | 'tauri';
      pickWorkspaceFolder?: () => Promise<string | null>;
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
      checkForUpdate?: (channel: DesktopUpdateChannel) => Promise<DesktopUpdateCheckResult>;
      installUpdate?: (channel?: DesktopUpdateChannel) => Promise<DesktopUpdateInstallResult | null>;
      getActiveProfile?: () => Promise<DesktopProfile | null>;
      getAstralPermissionStatus?: () => Promise<AstralPermissionStatus>;
      listAstralRunningApps?: () => Promise<AstralRunningApp[]>;
      openAstralPermissionSettings?: (permission: AstralPermissionKind) => Promise<void>;
      testAstralOverlayExclusion?: () => Promise<AstralOverlayExclusionResult>;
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
    },
  ) {
    this.routes = routes;
    this.mode = opts?.mode || 'web';
    this.pickWorkspaceFolder = opts?.pickWorkspaceFolder;
    this.listProfiles = opts?.listProfiles;
    this.upsertProfile = opts?.upsertProfile;
    this.switchProfile = opts?.switchProfile;
    this.disconnectProfile = opts?.disconnectProfile;
    this.pairRemoteStation = opts?.pairRemoteStation;
    this.checkForUpdateImpl = opts?.checkForUpdate;
    this.installUpdateImpl = opts?.installUpdate;
    this.getActiveProfile = opts?.getActiveProfile;
    this.getAstralPermissionStatus = opts?.getAstralPermissionStatus;
    this.listAstralRunningApps = opts?.listAstralRunningApps;
    this.openAstralPermissionSettings = opts?.openAstralPermissionSettings;
    this.testAstralOverlayExclusion = opts?.testAstralOverlayExclusion;
    this.startLocalDaemon = opts?.startLocalDaemon;
    this.setupLocalDaemon = opts?.setupLocalDaemon;
    this.getDaemonStatus = opts?.getDaemonStatus;
    this.stopLocalDaemon = opts?.stopLocalDaemon;
  }

  getCsrfToken(): string | null {
    return this.csrfToken;
  }

  setCsrfToken(token: string | null) {
    this.csrfToken = token;
  }

  async requestRaw(path: string, options: BridgeRequestOptions = {}) {
    const method = (options.method || 'GET').toUpperCase();
    const headers = { ...(options.headers || {}) };
    if (options.oneTimeBearer) {
      headers.Authorization = `Bearer ${options.oneTimeBearer}`;
    }
    if (['POST', 'PUT', 'PATCH', 'DELETE'].includes(method) && this.csrfToken && !options.oneTimeBearer) {
      headers['X-Aura-CSRF'] = this.csrfToken;
    }
    let parsedBody: unknown = options.body;
    if (typeof options.body === 'string') {
      try {
        parsedBody = JSON.parse(options.body);
      } catch {
        parsedBody = options.body;
      }
    }
    this.calls.push({
      path,
      method,
      headers,
      body: parsedBody,
      keepalive: options.keepalive,
      timeoutMs: options.timeoutMs,
      signal: options.signal,
    });
    const rawRes = this.routes(path, method, parsedBody, headers, options);
    const res = rawRes instanceof Promise ? await rawRes : rawRes;
    if (res instanceof AuraApiError) {
      const payload = { ...(res.details || {}), error: { code: res.code, message: res.message } };
      return {
        status: res.status,
        headers: new Headers(),
        text: async () => JSON.stringify(payload),
        json: async <T>() => payload as T,
      };
    }
    const textVal = typeof res === 'string' ? res : JSON.stringify(res ?? {});
    return {
      status: 200,
      headers: new Headers({ ETag: '"etag-v1"' }),
      text: async () => textVal,
      json: async <T>() => (typeof res === 'string' ? (res as unknown as T) : (res as T)),
    };
  }

  async requestBinary(path: string, options: BridgeRequestOptions = {}) {
    const method = (options.method || 'GET').toUpperCase();
    const headers = { ...(options.headers || {}) };
    if (options.oneTimeBearer) {
      headers.Authorization = `Bearer ${options.oneTimeBearer}`;
    }
    if (['POST', 'PUT', 'PATCH', 'DELETE'].includes(method) && this.csrfToken && !options.oneTimeBearer) {
      headers['X-Aura-CSRF'] = this.csrfToken;
    }
    this.calls.push({ path, method, headers, body: options.body, keepalive: options.keepalive });
    const res = this.routes(path, method, options.body, headers);
    if (res instanceof AuraApiError) {
      return {
        status: res.status,
        headers: new Headers(),
        bytes: new Uint8Array(),
      };
    }
    if (res instanceof Uint8Array || ArrayBuffer.isView(res)) {
      const view = res as ArrayBufferView;
      return {
        status: 200,
        headers: new Headers({ 'content-type': 'application/octet-stream' }),
        bytes: new Uint8Array(view.buffer, view.byteOffset, view.byteLength),
      };
    }
    if (res instanceof ArrayBuffer) {
      return {
        status: 200,
        headers: new Headers({ 'content-type': 'application/octet-stream' }),
        bytes: new Uint8Array(res),
      };
    }
    if (
      res &&
      typeof res === 'object' &&
      'bytes' in res &&
      ((res as { bytes?: unknown }).bytes instanceof Uint8Array || ArrayBuffer.isView((res as { bytes?: unknown }).bytes))
    ) {
      const typed = res as { bytes: ArrayBufferView; contentType?: string; status?: number };
      return {
        status: typed.status ?? 200,
        headers: new Headers({ 'content-type': typed.contentType || 'application/octet-stream' }),
        bytes: new Uint8Array(typed.bytes.buffer, typed.bytes.byteOffset, typed.bytes.byteLength),
      };
    }
    const textVal = typeof res === 'string' ? res : JSON.stringify(res ?? {});
    return {
      status: 200,
      headers: new Headers({ 'content-type': 'application/octet-stream' }),
      bytes: new TextEncoder().encode(textVal),
    };
  }

  async request<T>(path: string, options: BridgeRequestOptions = {}): Promise<T> {
    const resp = await this.requestRaw(path, options);
    if (resp.status >= 400) {
      const body = await resp.json<
        Record<string, unknown> & { error?: { code?: string; message?: string } }
      >();
      throw new AuraApiError(
        resp.status,
        body.error?.code || 'error',
        body.error?.message || 'Error',
        body,
      );
    }
    return resp.json<T>();
  }

  connectRealtime(listeners: RealtimeListeners): RealtimeTransport {
    this.listeners = listeners;
    this.markSubscribed();
    listeners.onStatusChange?.('connected');
    return {
      sendFrame: (f) => {
        this.sentFrames.push(f);
      },
      sendBinary: (b) => {
        this.sentBinary.push(b);
      },
      close: vi.fn(),
      getResumeState: () => ({ hubEpoch: 'epoch-1', lastWSSeq: 42 }),
    };
  }

  // As on a first connection to the server, nothing is replayed: a test must
  // await `subscribed` before its first frame, because loaded data can be on
  // screen before the app's realtime effect has run.
  emitFrame(frame: HubFrame) {
    if (!this.listeners) {
      throw new Error(`${frame.type} sent before the app subscribed: await bridge.subscribed first`);
    }
    if (frame.type === 'sync.required') {
      this.listeners?.onSyncRequired?.(frame);
    }
    this.listeners?.onFrame(frame);
  }

  emitAudio(frame: BinaryAudioFrame) {
    this.listeners?.onAudio?.(frame);
  }

  async signUnlockChallenge(req: UnlockSignRequest): Promise<UnlockProof> {
    if (req.domain === 'config') {
      return {
        nonce: req.nonce,
        sig_format: 'p1363',
        signature: 'c2lnbmF0dXJl',
      };
    }
    return {
      nonce: req.nonce,
      sig_format: 'p1363',
      signature_b64: 'c2lnbmF0dXJl',
    };
  }

  notify = vi.fn();

  async checkForUpdate(channel: DesktopUpdateChannel = 'stable'): Promise<DesktopUpdateCheckResult> {
    if (this.checkForUpdateImpl) {
      return this.checkForUpdateImpl(channel);
    }
    return { supported: this.mode === 'tauri', channel, update: null };
  }

  async installUpdate(channel?: DesktopUpdateChannel): Promise<DesktopUpdateInstallResult | null> {
    if (this.installUpdateImpl) {
      return this.installUpdateImpl(channel);
    }
    return null;
  }

  onUpdateProgress(listener: (event: DesktopUpdateProgressEvent) => void): () => void {
    this.updateProgressListeners.add(listener);
    return () => {
      this.updateProgressListeners.delete(listener);
    };
  }

  emitUpdateProgress(event: DesktopUpdateProgressEvent) {
    for (const listener of this.updateProgressListeners) {
      listener(event);
    }
  }

  onAstralFocusApproval(listener: (event: AstralFocusApprovalEvent) => void): () => void {
    this.astralFocusListeners.add(listener);
    return () => {
      this.astralFocusListeners.delete(listener);
    };
  }

  hasAstralFocusListener(): boolean {
    return this.astralFocusListeners.size > 0;
  }

  emitAstralFocusApproval(event: AstralFocusApprovalEvent) {
    for (const listener of this.astralFocusListeners) {
      listener(event);
    }
  }
}
