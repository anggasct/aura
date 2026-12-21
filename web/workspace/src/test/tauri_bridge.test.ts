import { afterEach, describe, expect, it, vi } from 'vitest';
import { AuraWorkspaceClient } from '../api/client';
import type { HubFrame } from '../api/types';
import {
  AuraApiError,
  DesktopBridgeError,
  TauriRuntimeBridge,
  WebRuntimeBridge,
  type DesktopUpdateProgressEvent,
} from '../platform/bridge';
import { base64ToBytes, bytesToBase64, sha256Hex } from '../platform/crypto';
import type { RealtimeStatus } from '../platform/ws';

async function flushMicrotasks(): Promise<void> {
  for (let i = 0; i < 8; i++) {
    await Promise.resolve();
  }
}

function createBridgeWithInvoke(
  fn: (cmd: string, args?: Record<string, unknown>) => Promise<unknown>,
): TauriRuntimeBridge {
  return new TauriRuntimeBridge({
    invoke: <T>(cmd: string, args?: Record<string, unknown>) => fn(cmd, args) as Promise<T>,
  });
}

describe('TauriRuntimeBridge binary uploads, reviewer_resume, realtime reconnect & error handling', () => {
  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it('sends binary Uint8Array and ArrayBuffer uploads via body_base64 preserving exact SHA-256', async () => {
    const raw = new Uint8Array([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0xff, 0xfe, 0xed]);
    const expectedSha = await sha256Hex(raw);
    const capturedInputs: Array<Record<string, unknown>> = [];

    const invoke = vi.fn(async (cmd: string, args?: Record<string, unknown>) => {
      if (cmd === 'profiles_list') {
        return { active_profile_id: 'prof_bin', profiles: [{ id: 'prof_bin' }] };
      }
      if (cmd === 'api_request') {
        const input = (args?.input || {}) as Record<string, unknown>;
        capturedInputs.push(input);
        return {
          status: 200,
          headers: { 'content-type': 'application/json' },
          body: JSON.stringify({
            attachment_id: 'att_1',
            sha256: expectedSha,
            size_bytes: raw.byteLength,
          }),
        };
      }
      return undefined;
    });

    const bridge = createBridgeWithInvoke(invoke);
    const client = new AuraWorkspaceClient(bridge);
    const file = {
      name: 'diagram.png',
      type: 'image/png',
      size: raw.byteLength,
      arrayBuffer: async () => raw.buffer.slice(raw.byteOffset, raw.byteOffset + raw.byteLength),
    } as unknown as File;

    await client.uploadAttachment('main/app/sess1', file);

    expect(capturedInputs).toHaveLength(1);
    const first = capturedInputs[0];
    expect(first.body).toBeNull();
    expect(typeof first.body_base64).toBe('string');
    const decoded = base64ToBytes(first.body_base64 as string);
    expect(Array.from(decoded)).toEqual(Array.from(raw));
    expect(await sha256Hex(decoded)).toBe(expectedSha);
    expect((first.headers as Record<string, string>)['X-Aura-Content-SHA256']).toBe(expectedSha);

    await bridge.requestRaw('/v1/app/attachments', {
      method: 'POST',
      body: raw.buffer.slice(0),
    });
    expect(capturedInputs).toHaveLength(2);
    expect(capturedInputs[1].body).toBeNull();
    expect(Array.from(base64ToBytes(capturedInputs[1].body_base64 as string))).toEqual(Array.from(raw));
  });

  it('routes reviewer_resume unlock challenges to aura-reviewer-resume-v1', async () => {
    const invoke = vi.fn(async (cmd: string) => {
      if (cmd === 'profiles_list') {
        return { active_profile_id: 'prof_rev', profiles: [{ id: 'prof_rev' }] };
      }
      if (cmd === 'sign_unlock_challenge') {
        return {
          nonce: '0123456789abcdef0123456789abcdef',
          sig_format: 'ed25519',
          signature_b64: 'cmV2aWV3ZXJfc2ln',
        };
      }
      return undefined;
    });

    const bridge = createBridgeWithInvoke(invoke);
    const proof = await bridge.signUnlockChallenge({
      domain: 'reviewer_resume',
      deviceId: 'dev_desktop_42',
      nonce: '0123456789abcdef0123456789abcdef',
    });

    expect(invoke).toHaveBeenCalledWith('sign_unlock_challenge', {
      profileId: 'prof_rev',
      challenge: {
        domain: 'aura-reviewer-resume-v1',
        device_id: 'dev_desktop_42',
        nonce: '0123456789abcdef0123456789abcdef',
      },
    });
    expect(proof).toEqual({
      nonce: '0123456789abcdef0123456789abcdef',
      sig_format: 'ed25519',
      signature_b64: 'cmV2aWV3ZXJfc2ln',
    });
  });

  it('reconnects Tauri realtime with resume query params, resets seq on hub_epoch change, and stops on device_revoked or close', async () => {
    vi.useFakeTimers();

    const wsPaths: string[] = [];
    const wsConnIds: string[] = [];
    let shouldFailConnect = false;

    const invoke = vi.fn(async (cmd: string, args?: Record<string, unknown>) => {
      if (cmd === 'profiles_list') {
        return { active_profile_id: 'prof_ws', profiles: [{ id: 'prof_ws' }] };
      }
      if (cmd === 'ws_connect') {
        wsConnIds.push(String(args?.connectionId || ''));
        wsPaths.push(String(args?.path || ''));
        if (shouldFailConnect) {
          throw { code: 'transport_failed', message: 'WebSocket handshake failed' };
        }
        return undefined;
      }
      return undefined;
    });

    const statuses: RealtimeStatus[] = [];
    const frames: HubFrame[] = [];
    const bridge = createBridgeWithInvoke(invoke);
    const transport = bridge.connectRealtime({
      onFrame: (f) => frames.push(f),
      onStatusChange: (s) => statuses.push(s),
    });

    await flushMicrotasks();
    expect(wsPaths).toEqual(['/v1/app/realtime']);
    expect(statuses).toEqual(['connecting', 'connected']);
    const connId = wsConnIds[0];

    window.dispatchEvent(
      new CustomEvent('aura://ws-text', {
        detail: {
          connection_id: connId,
          text: JSON.stringify({
            stream: 'chat',
            type: 'turn.delta',
            hub_epoch: 'epoch-1',
            ws_seq: 7,
          }),
        },
      }),
    );
    expect(transport.getResumeState()).toEqual({ hubEpoch: 'epoch-1', lastWSSeq: 7 });

    shouldFailConnect = true;
    window.dispatchEvent(
      new CustomEvent('aura://ws-closed', {
        detail: { connection_id: connId, reason: 'transport_error' },
      }),
    );
    expect(statuses[statuses.length - 1]).toBe('reconnecting');

    await vi.advanceTimersByTimeAsync(800);
    await flushMicrotasks();
    expect(wsPaths).toEqual(['/v1/app/realtime', '/v1/app/realtime?hub_epoch=epoch-1&last_ws_seq=7']);

    shouldFailConnect = false;
    await vi.advanceTimersByTimeAsync(1600);
    await flushMicrotasks();
    expect(wsPaths).toHaveLength(3);
    expect(wsPaths[2]).toBe('/v1/app/realtime?hub_epoch=epoch-1&last_ws_seq=7');
    expect(statuses[statuses.length - 1]).toBe('connected');

    window.dispatchEvent(
      new CustomEvent('aura://ws-text', {
        detail: {
          connection_id: connId,
          text: JSON.stringify({
            stream: 'system',
            type: 'sync.required',
            hub_epoch: 'epoch-2',
            ws_seq: 2,
          }),
        },
      }),
    );
    expect(transport.getResumeState()).toEqual({ hubEpoch: 'epoch-2', lastWSSeq: 2 });

    window.dispatchEvent(
      new CustomEvent('aura://ws-closed', {
        detail: { connection_id: connId, reason: 'closed' },
      }),
    );
    await vi.advanceTimersByTimeAsync(800);
    await flushMicrotasks();
    expect(wsPaths[3]).toBe('/v1/app/realtime?hub_epoch=epoch-2&last_ws_seq=2');

    window.dispatchEvent(
      new CustomEvent('aura://ws-closed', {
        detail: { connection_id: connId, reason: 'device_revoked' },
      }),
    );
    expect(statuses[statuses.length - 1]).toBe('revoked');

    await vi.advanceTimersByTimeAsync(30000);
    await flushMicrotasks();
    expect(wsPaths).toHaveLength(4);
    expect(frames).toHaveLength(2);

    const transport2 = bridge.connectRealtime({
      onFrame: () => undefined,
      onStatusChange: (s) => statuses.push(s),
    });
    await flushMicrotasks();
    const connId2 = wsConnIds[wsConnIds.length - 1];
    window.dispatchEvent(
      new CustomEvent('aura://ws-closed', {
        detail: { connection_id: connId2, reason: 'closed' },
      }),
    );
    transport2.close();
    const countAfterClose = wsPaths.length;
    await vi.advanceTimersByTimeAsync(30000);
    await flushMicrotasks();
    expect(wsPaths).toHaveLength(countAfterClose);
    expect(statuses[statuses.length - 1]).toBe('closed');
  });

  it('normalizes Rust DesktopError invoke rejections and preserves AuraApiError.details', async () => {
    const invoke = vi.fn(async (cmd: string) => {
      if (cmd === 'profiles_list') {
        return { active_profile_id: 'prof_err', profiles: [{ id: 'prof_err' }] };
      }
      if (cmd === 'sign_unlock_challenge') {
        throw {
          code: 'user_presence_required',
          message: 'explicit user presence confirmation is required to sign unlock challenge',
        };
      }
      if (cmd === 'api_request') {
        return {
          status: 422,
          headers: { 'content-type': 'application/json' },
          body: JSON.stringify({
            error: {
              code: 'validation_failed',
              message: 'Patch validation failed',
            },
            errors: [{ path: 'models.default', message: 'unknown model' }],
            retry_after_seconds: 5,
          }),
        };
      }
      return undefined;
    });

    const bridge = createBridgeWithInvoke(invoke);

    let invokeErr: unknown;
    try {
      await bridge.signUnlockChallenge({
        domain: 'reviewer_resume',
        deviceId: 'dev_1',
        nonce: '0123456789abcdef0123456789abcdef',
      });
    } catch (err) {
      invokeErr = err;
    }
    expect(invokeErr).toBeInstanceOf(Error);
    expect(invokeErr).toBeInstanceOf(DesktopBridgeError);
    expect((invokeErr as DesktopBridgeError).code).toBe('user_presence_required');
    expect((invokeErr as DesktopBridgeError).message).toBe(
      'explicit user presence confirmation is required to sign unlock challenge',
    );

    let apiErr: unknown;
    try {
      await bridge.request('/v1/app/config/apply', { method: 'POST', body: '{}' });
    } catch (err) {
      apiErr = err;
    }
    expect(apiErr).toBeInstanceOf(AuraApiError);
    const typedApiErr = apiErr as AuraApiError;
    expect(typedApiErr.status).toBe(422);
    expect(typedApiErr.code).toBe('validation_failed');
    expect(typedApiErr.message).toBe('Patch validation failed');
    expect(typedApiErr.details).toEqual({
      error: {
        code: 'validation_failed',
        message: 'Patch validation failed',
      },
      errors: [{ path: 'models.default', message: 'unknown model' }],
      retry_after_seconds: 5,
    });
  });

  it('wires Desktop updater_check, updater_install, and aura://update-progress events cleanly across Tauri and Web bridges', async () => {
    const webBridge = new WebRuntimeBridge();
    const webCheck = await webBridge.checkForUpdate('preview');
    expect(webCheck).toEqual({ supported: false, channel: 'preview', update: null });
    expect(await webBridge.installUpdate('preview')).toBeNull();
    const webUnsub = webBridge.onUpdateProgress(() => undefined);
    expect(() => webUnsub()).not.toThrow();

    const invoke = vi.fn(async (cmd: string, args?: Record<string, unknown>) => {
      if (cmd === 'updater_check') {
        const channel = args?.channel === 'preview' ? 'preview' : 'stable';
        return {
          version: channel === 'preview' ? '0.2.1-preview.5' : '0.2.0',
          url: 'https://github.com/anggasct/aura/releases/download/v0.2.0/aura-desktop-linux-x64.AppImage',
          pub_date: '2026-12-21T00:00:00Z',
          notes: 'Signed desktop release',
          channel,
          verified: true,
        };
      }
      if (cmd === 'updater_install') {
        return {
          version: '0.2.1-preview.5',
          url: 'https://github.com/anggasct/aura/releases/download/desktop-latest/aura-desktop-linux-x64.AppImage',
          installed: true,
        };
      }
      return undefined;
    });

    const tauriBridge = createBridgeWithInvoke(invoke);
    const checkRes = await tauriBridge.checkForUpdate('preview');
    expect(invoke).toHaveBeenCalledWith('updater_check', { channel: 'preview' });
    expect(checkRes.supported).toBe(true);
    expect(checkRes.channel).toBe('preview');
    expect(checkRes.update?.version).toBe('0.2.1-preview.5');
    expect(checkRes.update?.verified).toBe(true);

    const progressEvents: DesktopUpdateProgressEvent[] = [];
    const unlisten = tauriBridge.onUpdateProgress((evt) => {
      progressEvents.push(evt);
    });

    window.dispatchEvent(
      new CustomEvent('aura://update-progress', {
        detail: { downloaded_bytes: 512, total_bytes: 1024, phase: 'downloading' },
      }),
    );
    window.dispatchEvent(
      new CustomEvent('aura://update-progress', {
        detail: { downloaded_bytes: 1024, total_bytes: 1024, phase: 'stopping_sidecar' },
      }),
    );
    expect(progressEvents).toEqual([
      { downloaded_bytes: 512, total_bytes: 1024, phase: 'downloading' },
      { downloaded_bytes: 1024, total_bytes: 1024, phase: 'stopping_sidecar' },
    ]);

    unlisten();
    window.dispatchEvent(
      new CustomEvent('aura://update-progress', {
        detail: { downloaded_bytes: 1024, total_bytes: 1024, phase: 'restarting' },
      }),
    );
    expect(progressEvents).toHaveLength(2);

    const installRes = await tauriBridge.installUpdate('preview');
    expect(invoke).toHaveBeenCalledWith('updater_install', {
      confirmedByOperator: true,
      channel: 'preview',
    });
    expect(installRes?.installed).toBe(true);
  });

  it('routes Tauri client.logout() through profile_disconnect instead of cookie-only /v1/app/web/logout', async () => {
    const apiPaths: string[] = [];
    const invoke = vi.fn(async (cmd: string, args?: Record<string, unknown>) => {
      if (cmd === 'profiles_list') {
        return {
          active_profile_id: 'prof_local',
          profiles: [
            { id: 'prof_local', name: 'Local Station', mode: 'local', base_url: 'http://127.0.0.1:8285' },
          ],
        };
      }
      if (cmd === 'profile_disconnect') {
        return {
          active_profile_id: 'prof_local',
          profiles: [
            { id: 'prof_local', name: 'Local Station', mode: 'local', base_url: 'http://127.0.0.1:8285' },
          ],
        };
      }
      if (cmd === 'api_request') {
        const input = (args?.input || {}) as { path?: string };
        apiPaths.push(String(input.path || ''));
        return { status: 403, headers: {}, body: '{"error":{"code":"forbidden","message":"cookie required"}}' };
      }
      return undefined;
    });

    const bridge = createBridgeWithInvoke(invoke);
    bridge.setCsrfToken('csrf_tok');
    const client = new AuraWorkspaceClient(bridge);

    await expect(client.logout()).resolves.toBeUndefined();
    expect(invoke).toHaveBeenCalledWith('profile_disconnect', {
      profileId: 'prof_local',
      clearCredentials: false,
    });
    expect(apiPaths).not.toContain('/v1/app/web/logout');
    expect(bridge.getCsrfToken()).toBeNull();

    await bridge.upsertProfile({
      id: 'remote-home',
      name: 'Remote · aura.example',
      mode: 'remote',
      base_url: 'https://aura.example',
    });
    expect(invoke).toHaveBeenCalledWith('profile_upsert', {
      input: {
        id: 'remote-home',
        name: 'Remote · aura.example',
        mode: 'remote',
        base_url: 'https://aura.example',
      },
    });
  });

  it('fetches authenticated binary attachments via requestBinary decoding body_base64 losslessly', async () => {
    const expectedBytes = new Uint8Array([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0xfe, 0xff, 0x42]);
    const expectedSha = await sha256Hex(expectedBytes);
    const capturedInputs: Array<Record<string, unknown>> = [];

    const invoke = vi.fn(async (cmd: string, args?: Record<string, unknown>) => {
      if (cmd === 'profiles_list') {
        return { active_profile_id: 'prof_dl', profiles: [{ id: 'prof_dl' }] };
      }
      if (cmd === 'api_request') {
        capturedInputs.push((args?.input || {}) as Record<string, unknown>);
        return {
          status: 200,
          headers: { 'content-type': 'image/png' },
          body: '',
          body_base64: bytesToBase64(expectedBytes),
        };
      }
      return undefined;
    });

    const bridge = createBridgeWithInvoke(invoke);
    const client = new AuraWorkspaceClient(bridge);
    const fetched = await client.fetchAttachmentBytes('art_img_99');

    expect(capturedInputs).toHaveLength(1);
    expect(capturedInputs[0].path).toBe('/v1/app/attachments/art_img_99');
    expect(capturedInputs[0].response_encoding).toBe('base64');
    expect(fetched.mediaType).toBe('image/png');
    expect(Array.from(fetched.bytes)).toEqual(Array.from(expectedBytes));
    expect(await sha256Hex(fetched.bytes)).toBe(expectedSha);

    const emptyInvoke = vi.fn(async (cmd: string) => {
      if (cmd === 'profiles_list') {
        return { active_profile_id: 'prof_dl', profiles: [{ id: 'prof_dl' }] };
      }
      if (cmd === 'api_request') {
        return {
          status: 200,
          headers: { 'content-type': 'application/octet-stream' },
          body: 'should-be-ignored-when-body-base64-present',
          body_base64: '',
        };
      }
      return undefined;
    });
    const emptyClient = new AuraWorkspaceClient(createBridgeWithInvoke(emptyInvoke));
    const emptyFetched = await emptyClient.fetchAttachmentBytes('art_empty');
    expect(emptyFetched.bytes.byteLength).toBe(0);
  });
});
