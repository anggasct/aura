import type { DesktopProfile, HubFrame, UnlockProof, WebAuthnRequestOptions } from '../api/types';
import {
  buildApprovalUnlockMessage,
  buildOperationUnlockMessage,
  buildReviewerResumeMessage,
  bytesToBase64,
  signPayloadP256,
} from './crypto';
import { getWebAuthnUnlockProof, isWebAuthnSupported } from './webauthn';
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

  constructor(status: number, code: string, message: string) {
    super(message);
    this.name = 'AuraApiError';
    this.status = status;
    this.code = code;
  }
}

export interface BridgeRequestOptions {
  method?: string;
  headers?: Record<string, string>;
  body?: BodyInit | null;
  rawResponse?: boolean;
  oneTimeBearer?: string;
}

export interface UnlockSignRequest {
  domain: 'approval' | 'operation' | 'config' | 'reviewer_resume';
  nonce: string;
  deviceId: string;
  tokenId?: string;
  action?: string;
  argumentsDigest?: string;
  operationId?: string;
  requestDigest?: string;
  previewDigest?: string;
  webauthnOptions?: WebAuthnRequestOptions;
}

export interface RuntimeBridge {
  readonly mode: 'web' | 'tauri';
  getCsrfToken(): string | null;
  setCsrfToken(token: string | null): void;
  request<T>(path: string, options?: BridgeRequestOptions): Promise<T>;
  requestRaw(path: string, options?: BridgeRequestOptions): Promise<{ status: number; headers: Headers; text: () => Promise<string>; json: <T>() => Promise<T> }>;
  connectRealtime(listeners: RealtimeListeners): RealtimeTransport;
  signUnlockChallenge(req: UnlockSignRequest): Promise<UnlockProof>;
  notify(title: string, body: string, deepLink?: string): void;
  listProfiles?: () => Promise<DesktopProfile[]>;
  switchProfile?: (profileId: string) => Promise<void>;
  pickWorkspaceFolder?: () => Promise<string | null>;
  triggerPanicKillSwitch?: () => Promise<void>;
}

const MUTATING_METHODS = new Set(['POST', 'PUT', 'PATCH', 'DELETE']);

export class WebRuntimeBridge implements RuntimeBridge {
  readonly mode = 'web' as const;
  private csrfToken: string | null = null;

  getCsrfToken(): string | null {
    return this.csrfToken;
  }

  setCsrfToken(token: string | null) {
    this.csrfToken = token;
  }

  async requestRaw(
    path: string,
    options: BridgeRequestOptions = {},
  ): Promise<{ status: number; headers: Headers; text: () => Promise<string>; json: <T>() => Promise<T> }> {
    const method = (options.method || 'GET').toUpperCase();
    const headers = new Headers(options.headers);
    if (options.oneTimeBearer) {
      headers.set('Authorization', `Bearer ${options.oneTimeBearer}`);
    }
    if (MUTATING_METHODS.has(method) && this.csrfToken && !options.oneTimeBearer) {
      headers.set('X-Aura-CSRF', this.csrfToken);
    }
    if (options.body && typeof options.body === 'string' && !headers.has('Content-Type')) {
      headers.set('Content-Type', 'application/json');
    }
    const resp = await fetch(path, {
      method,
      headers,
      body: options.body ?? undefined,
      credentials: 'include',
    });
    return {
      status: resp.status,
      headers: resp.headers,
      text: () => resp.text(),
      json: <T>() => resp.json() as Promise<T>,
    };
  }

  async request<T>(path: string, options: BridgeRequestOptions = {}): Promise<T> {
    const resp = await this.requestRaw(path, options);
    if (resp.status < 200 || resp.status >= 300) {
      let code = 'request_failed';
      let message = `Request failed (${resp.status})`;
      try {
        const body = (await resp.json()) as {
          error?: { code?: string; message?: string } | string;
          code?: string;
          message?: string;
        };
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
      throw new AuraApiError(resp.status, code, message);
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
    } else if (req.domain === 'reviewer_resume') {
      message = buildReviewerResumeMessage(req.deviceId, req.nonce);
    } else {
      throw new Error('Passkey is required for this protected configuration action.');
    }
    const sig = await signPayloadP256(message);
    return {
      nonce: req.nonce,
      sig_format: sig.sig_format,
      signature_b64: sig.signature_b64,
      signature: sig.signature_b64,
    };
  }

  notify(title: string, body: string) {
    if (typeof Notification !== 'undefined' && Notification.permission === 'granted') {
      new Notification(title, { body });
    }
  }
}

interface TauriInternals {
  invoke: <T>(cmd: string, args?: Record<string, unknown>) => Promise<T>;
}

function getTauriInternals(): TauriInternals | null {
  if (typeof window === 'undefined') return null;
  const win = window as unknown as { __TAURI_INTERNALS__?: TauriInternals };
  return win.__TAURI_INTERNALS__ || null;
}

export class TauriRuntimeBridge implements RuntimeBridge {
  readonly mode = 'tauri' as const;
  private readonly internals: TauriInternals;
  private csrfToken: string | null = null;

  constructor(internals: TauriInternals) {
    this.internals = internals;
  }

  getCsrfToken(): string | null {
    return this.csrfToken;
  }

  setCsrfToken(token: string | null) {
    this.csrfToken = token;
  }

  async requestRaw(
    path: string,
    options: BridgeRequestOptions = {},
  ): Promise<{ status: number; headers: Headers; text: () => Promise<string>; json: <T>() => Promise<T> }> {
    const method = (options.method || 'GET').toUpperCase();
    let bodyText: string | undefined;
    let bodyBase64: string | undefined;
    if (typeof options.body === 'string') {
      bodyText = options.body;
    } else if (options.body instanceof Uint8Array) {
      bodyBase64 = bytesToBase64(options.body);
    } else if (options.body instanceof ArrayBuffer) {
      bodyBase64 = bytesToBase64(options.body);
    }
    const res = await this.internals.invoke<{
      status: number;
      headers?: Record<string, string>;
      body: string;
    }>('api_request', {
      path,
      method,
      headers: options.headers || {},
      body: bodyText,
      body_base64: bodyBase64,
    });
    const headers = new Headers(res.headers || {});
    return {
      status: res.status,
      headers,
      text: async () => res.body,
      json: async <T>() => JSON.parse(res.body) as T,
    };
  }

  async request<T>(path: string, options: BridgeRequestOptions = {}): Promise<T> {
    const resp = await this.requestRaw(path, options);
    if (resp.status < 200 || resp.status >= 300) {
      let code = 'request_failed';
      let message = `HTTP ${resp.status}`;
      try {
        const parsed = await resp.json<{ error?: { code?: string; message?: string }; code?: string; message?: string }>();
        code = parsed.error?.code || parsed.code || code;
        message = parsed.error?.message || parsed.message || message;
      } catch {
        message = `HTTP ${resp.status}`;
      }
      throw new AuraApiError(resp.status, code, message);
    }
    if (resp.status === 204) {
      return undefined as T;
    }
    return resp.json<T>();
  }

  connectRealtime(listeners: RealtimeListeners): RealtimeTransport {
    let hubEpoch = '';
    let lastWSSeq = 0;
    const onText = (evt: Event) => {
      const detail = (evt as CustomEvent<string>).detail;
      try {
        const frame = JSON.parse(detail) as HubFrame;
        if (frame.hub_epoch) hubEpoch = frame.hub_epoch;
        if (typeof frame.ws_seq === 'number' && frame.ws_seq > lastWSSeq) lastWSSeq = frame.ws_seq;
        if (frame.type === 'sync.required') listeners.onSyncRequired?.(frame);
        listeners.onFrame(frame);
      } catch {
        return;
      }
    };
    const onBinary = (evt: Event) => {
      const detail = (evt as CustomEvent<number[]>).detail;
      const decoded = decodeBinaryAudioFrame(new Uint8Array(detail));
      if (decoded && decoded.tag === AUDIO_TAG_OUT) {
        listeners.onAudio?.(decoded);
      }
    };
    window.addEventListener('aura:ws:text', onText);
    window.addEventListener('aura:ws:binary', onBinary);
    listeners.onStatusChange?.('connecting');
    void this.internals
      .invoke('ws_connect', { hub_epoch: hubEpoch, last_ws_seq: lastWSSeq })
      .then(() => listeners.onStatusChange?.('connected'))
      .catch(() => listeners.onStatusChange?.('reconnecting'));

    return {
      sendFrame: (frame) => {
        void this.internals.invoke('ws_send_text', { payload: JSON.stringify(frame) });
      },
      sendBinary: (data) => {
        void this.internals.invoke('ws_send_binary', { payload: Array.from(data) });
      },
      close: () => {
        window.removeEventListener('aura:ws:text', onText);
        window.removeEventListener('aura:ws:binary', onBinary);
        void this.internals.invoke('ws_close', {});
        listeners.onStatusChange?.('closed');
      },
      getResumeState: () => ({ hubEpoch, lastWSSeq }),
    };
  }

  async signUnlockChallenge(req: UnlockSignRequest): Promise<UnlockProof> {
    return this.internals.invoke<UnlockProof>('sign_unlock_challenge', {
      domain: req.domain,
      nonce: req.nonce,
      device_id: req.deviceId,
      token_id: req.tokenId,
      action: req.action,
      arguments_digest: req.argumentsDigest,
      operation_id: req.operationId,
      request_digest: req.requestDigest,
      preview_digest: req.previewDigest,
    });
  }

  notify(title: string, body: string, deepLink?: string) {
    void this.internals.invoke('notify_operator', { title, body, deep_link: deepLink });
  }

  listProfiles = () => this.internals.invoke<DesktopProfile[]>('profiles_list');
  switchProfile = (profileId: string) => this.internals.invoke<void>('profile_switch', { profile_id: profileId });
  pickWorkspaceFolder = () => this.internals.invoke<string | null>('workspace_pick_folder');
  triggerPanicKillSwitch = () => this.internals.invoke<void>('panic_kill_switch');
}

export function createRuntimeBridge(): RuntimeBridge {
  const tauri = getTauriInternals();
  if (tauri) {
    return new TauriRuntimeBridge(tauri);
  }
  return new WebRuntimeBridge();
}
