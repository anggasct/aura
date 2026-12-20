import { describe, expect, it, vi } from 'vitest';
import { AuraWorkspaceClient } from '../api/client';
import { createRuntimeBridge, TauriRuntimeBridge, WebRuntimeBridge } from '../platform/bridge';
import { generateAndStoreDeviceKey, verifyServerIdentityProof } from '../platform/crypto';
import {
  AUDIO_CODEC_PCM16_16K_MONO,
  AUDIO_TAG_IN,
  AUDIO_TAG_OUT,
  WebSocketRealtimeClient,
  decodeBinaryAudioFrame,
  encodeBinaryAudioFrame,
} from '../platform/ws';

describe('Zero-localStorage Auth, CSRF, Strict Unlock Proofs, WS Resume & Tauri Bridge', () => {
  it('never writes credentials or tokens to localStorage or sessionStorage during session exchange, Passkey login, and me rehydration', async () => {
    const localSetSpy = vi.spyOn(Storage.prototype, 'setItem');
    const fetchMock = vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
      const url = String(input);
      if (url === '/v1/app/web/session') {
        expect(init?.credentials).toBe('include');
        const hdrs = new Headers(init?.headers);
        expect(hdrs.get('Authorization')).toBe('Bearer aura_dev_onetime_secret');
        return new Response(
          JSON.stringify({
            device_id: 'dev_web_1',
            owner_id: 'owner_1',
            device_name: 'Operator Browser',
            platform: 'web',
            capabilities: ['chat', 'approvals', 'canvas', 'voice', 'config_admin'],
            csrf_token: 'csrf_live_abc',
            expires_at: '2026-12-27T00:00:00Z',
          }),
          { status: 200, headers: { 'Content-Type': 'application/json' } },
        );
      }
      if (url === '/v1/app/web/auth/login/finish') {
        const parsed = JSON.parse(String(init?.body)) as Record<string, unknown>;
        expect(parsed.challenge).toBe('chal_b64url');
        expect('challenge_id' in parsed).toBe(false);
        return new Response(
          JSON.stringify({
            device_id: 'dev_web_1',
            owner_id: 'owner_1',
            device_name: 'Operator Browser',
            platform: 'web',
            capabilities: ['chat'],
            csrf_token: 'csrf_passkey_ok',
            expires_at: '2026-12-27T00:00:00Z',
          }),
          { status: 200 },
        );
      }
      if (url === '/v1/app/sessions/main%2Fapp%2Fabc/cancel') {
        expect(init?.credentials).toBe('include');
        const hdrs = new Headers(init?.headers);
        expect(hdrs.get('Authorization')).toBeNull();
        expect(hdrs.get('X-Aura-CSRF')).toBe('csrf_passkey_ok');
        return new Response(JSON.stringify({ session_id: 'main/app/abc', cancelled: true }), { status: 200 });
      }
      if (url === '/v1/app/web/me') {
        expect(init?.credentials).toBe('include');
        return new Response(
          JSON.stringify({
            device_id: 'dev_web_1',
            owner_id: 'owner_1',
            device_name: 'Operator Browser',
            platform: 'web',
            capabilities: ['chat'],
            csrf_token: 'csrf_rehydrated_xyz',
          }),
          { status: 200 },
        );
      }
      return new Response('{}', { status: 200 });
    });
    vi.stubGlobal('fetch', fetchMock);

    const bridge = new WebRuntimeBridge();
    const client = new AuraWorkspaceClient(bridge);

    await client.exchangeWebSession('aura_dev_onetime_secret');
    expect(bridge.getCsrfToken()).toBe('csrf_live_abc');

    await client.finishPasskeyLogin(
      {
        credential_id: 'cred_1',
        client_data_json: 'Y2xpZW50',
        authenticator_data: 'YXV0aA',
        signature: 'c2ln',
      },
      'chal_b64url',
    );
    expect(bridge.getCsrfToken()).toBe('csrf_passkey_ok');

    await client.cancelSession('main/app/abc');
    await client.getMe();
    expect(bridge.getCsrfToken()).toBe('csrf_rehydrated_xyz');

    expect(localSetSpy).not.toHaveBeenCalled();
    expect(localStorage.length).toBe(0);
    expect(sessionStorage.length).toBe(0);

    vi.unstubAllGlobals();
    localSetSpy.mockRestore();
  });

  it('fails closed on invalid identity proofs or missing WebCrypto subtle', async () => {
    const okBadFp = await verifyServerIdentityProof({
      fingerprint: 'sha256:0000000000000000000000000000000000000000000000000000000000000000',
      publicKeyEd25519: btoa('a'.repeat(32)),
      nonce: '0123456789abcdef',
      publicBaseUrl: 'https://aura.example.com',
      signature: btoa('b'.repeat(64)),
    });
    expect(okBadFp).toBe(false);

    const origCrypto = globalThis.crypto;
    vi.stubGlobal('crypto', {});
    await expect(generateAndStoreDeviceKey()).rejects.toThrow(/WebCrypto is unavailable/i);
    vi.stubGlobal('crypto', origCrypto);
  });

  it('constructs same-origin WS URL with hub_epoch/last_ws_seq and zero token query params', () => {
    const url = WebSocketRealtimeClient.defaultSameOriginUrl('epoch-99', 128);
    expect(url).toContain('/v1/app/realtime');
    expect(url).toContain('hub_epoch=epoch-99');
    expect(url).toContain('last_ws_seq=128');
    expect(url).not.toContain('token=');
    expect(url).not.toContain('access_token=');
  });

  it('encodes and decodes 8-byte big-endian binary audio frames (0x10/0x11)', () => {
    const pcm = new Uint8Array([0x01, 0x02, 0x03, 0x04]);
    const encodedIn = encodeBinaryAudioFrame(AUDIO_TAG_IN, 0, 77, AUDIO_CODEC_PCM16_16K_MONO, pcm);
    expect(encodedIn.byteLength).toBe(12);
    expect(encodedIn[0]).toBe(0x10);

    const decodedIn = decodeBinaryAudioFrame(encodedIn);
    expect(decodedIn?.tag).toBe(AUDIO_TAG_IN);
    expect(decodedIn?.seq).toBe(77);
    expect(decodedIn?.codecId).toBe(AUDIO_CODEC_PCM16_16K_MONO);
    expect(Array.from(decodedIn?.pcm16 || [])).toEqual([1, 2, 3, 4]);

    const encodedOut = encodeBinaryAudioFrame(AUDIO_TAG_OUT, 1, 177, AUDIO_CODEC_PCM16_16K_MONO, pcm);
    const decodedOut = decodeBinaryAudioFrame(encodedOut);
    expect(decodedOut?.tag).toBe(AUDIO_TAG_OUT);
    expect(decodedOut?.flags).toBe(1);
    expect(decodedOut?.seq).toBe(177);
  });

  it('delegates TauriRuntimeBridge IPC payloads and strict UnlockProof shapes matching Rust lib.rs', async () => {
    const invoke = vi.fn(async (cmd: string) => {
      if (cmd === 'profiles_list') {
        return {
          active_profile_id: 'prof_local',
          profiles: [{ id: 'prof_local', name: 'Local', mode: 'local', base_url: 'http://127.0.0.1:8285' }],
        };
      }
      if (cmd === 'api_request') {
        return {
          status: 200,
          headers: {},
          body: JSON.stringify({
            device_id: 'dev_desktop_1',
            owner_id: 'owner_1',
            device_name: 'MacBook',
            platform: 'macos',
            capabilities: ['chat'],
          }),
        };
      }
      if (cmd === 'sign_unlock_challenge') {
        return { nonce: 'n'.repeat(32), sig_format: 'ed25519', signature_b64: 'c2lnX2VkMjU1MTk=' };
      }
      return undefined;
    });
    (window as unknown as { __TAURI_INTERNALS__?: { invoke: typeof invoke } }).__TAURI_INTERNALS__ = { invoke };

    const bridge = createRuntimeBridge();
    expect(bridge).toBeInstanceOf(TauriRuntimeBridge);
    expect(bridge.mode).toBe('tauri');

    const client = new AuraWorkspaceClient(bridge);
    const me = await client.getMe();
    expect(me.device_id).toBe('dev_desktop_1');
    expect(invoke).toHaveBeenCalledWith('api_request', {
      input: expect.objectContaining({ profile_id: 'prof_local', path: '/v1/app/web/me', method: 'GET' }),
    });

    const approvalProof = await bridge.signUnlockChallenge({
      domain: 'approval',
      nonce: 'n'.repeat(32),
      deviceId: 'dev_desktop_1',
      tokenId: 'tok_1',
      action: 'approve',
      argumentsDigest: 'a'.repeat(64),
    });
    expect(approvalProof).toEqual({
      nonce: 'n'.repeat(32),
      sig_format: 'ed25519',
      signature_b64: 'c2lnX2VkMjU1MTk=',
    });
    expect('signature' in approvalProof).toBe(false);

    const configProof = await bridge.signUnlockChallenge({
      domain: 'config',
      nonce: 'n'.repeat(32),
      deviceId: 'dev_desktop_1',
      baseRevision: 4,
      payloadSha256: 'b'.repeat(64),
    });
    expect(configProof).toEqual({
      nonce: 'n'.repeat(32),
      sig_format: 'ed25519',
      signature: 'c2lnX2VkMjU1MTk=',
    });
    expect('signature_b64' in configProof).toBe(false);

    bridge.notify('Approval Required', 'Confirm tool run', '/ops/inbox');
    expect(invoke).toHaveBeenCalledWith('notify_operator', {
      request: {
        title: 'Approval Required',
        body: 'Confirm tool run',
        deep_link_route: '/ops/inbox',
      },
    });

    delete (window as unknown as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__;
  });
});
