import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { AuraWorkspaceClient } from '../api/client';
import type { ConfigUnlockProof, HubFrame } from '../api/types';
import { App } from '../App';
import { ServerUpdatePanel } from '../features/settings/ServerUpdatePanel';
import {
  AuraApiError,
  TauriRuntimeBridge,
  WEB_CLIENT_PLATFORM,
  WEB_CLIENT_VERSION,
  WebRuntimeBridge,
  type BridgeRequestOptions,
  type RuntimeBridge,
  type ServerVersionDriftEvent,
  type UnlockSignRequest,
} from '../platform/bridge';
import { buildSystemUpdateMessage, generateAndStoreDeviceKey } from '../platform/crypto';
import type { RealtimeListeners, RealtimeTransport } from '../platform/ws';

const SAMPLE_SHA256 = 'a1b2c3d4e5f60718293a4b5c6d7e8f90123456789abcdef0123456789abcdef0';
const BACKUP_SHA256 = 'ffeeddccbbaa99887766554433221100ffeeddccbbaa99887766554433221100';

class TestBridge implements RuntimeBridge {
  readonly mode: 'web' | 'tauri';
  private csrf: string | null = 'csrf_test';
  private readonly driftListeners = new Set<(event: ServerVersionDriftEvent) => void>();
  readonly requests: Array<{ path: string; options: BridgeRequestOptions }> = [];
  readonly signCalls: UnlockSignRequest[] = [];
  private readonly responder: (path: string, options: BridgeRequestOptions) => unknown;

  constructor(
    responder: (path: string, options: BridgeRequestOptions) => unknown,
    mode: 'web' | 'tauri' = 'web',
  ) {
    this.responder = responder;
    this.mode = mode;
  }

  getCsrfToken(): string | null {
    return this.csrf;
  }

  setCsrfToken(token: string | null): void {
    this.csrf = token;
  }

  onServerVersionDrift(listener: (event: ServerVersionDriftEvent) => void): () => void {
    this.driftListeners.add(listener);
    return () => {
      this.driftListeners.delete(listener);
    };
  }

  emitDrift(event: ServerVersionDriftEvent) {
    for (const l of this.driftListeners) {
      l(event);
    }
  }

  async requestRaw(path: string, options: BridgeRequestOptions = {}) {
    this.requests.push({ path, options });
    const data = this.responder(path, options);
    return {
      status: 200,
      headers: new Headers(),
      text: async () => (typeof data === 'string' ? data : JSON.stringify(data)),
      json: async <T,>() => data as T,
    };
  }

  async requestBinary(path: string, options: BridgeRequestOptions = {}) {
    this.requests.push({ path, options });
    return { status: 200, headers: new Headers(), bytes: new Uint8Array() };
  }

  async request<T>(path: string, options: BridgeRequestOptions = {}): Promise<T> {
    this.requests.push({ path, options });
    return this.responder(path, options) as T;
  }

  connectRealtime(_listeners: RealtimeListeners): RealtimeTransport {
    return {
      sendFrame: () => undefined,
      sendBinary: () => undefined,
      close: () => undefined,
      getResumeState: () => ({ hubEpoch: '', lastWSSeq: 0 }),
    };
  }

  async signUnlockChallenge(req: UnlockSignRequest): Promise<ConfigUnlockProof> {
    this.signCalls.push(req);
    return {
      nonce: req.nonce,
      sig_format: 'p1363',
      signature: 'c2lnbmF0dXJl',
    };
  }

  notify(): void {}
  async checkForUpdate(channel: 'stable' | 'preview' = 'stable') {
    return { supported: false, channel, update: null };
  }
  async installUpdate() {
    return null;
  }
  onUpdateProgress() {
    return () => undefined;
  }
}

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
});

describe('System update signing, client headers, and version drift', () => {
  it('builds canonical NUL-delimited system update message matching Go format', () => {
    const msg = buildSystemUpdateMessage({
      deviceId: 'dev_owner_1',
      nonce: '0123456789abcdef0123456789abcdef',
      action: 'apply',
      targetVersion: 'v0.5.0',
      targetSha256: SAMPLE_SHA256.toUpperCase(),
    });
    const decoded = new TextDecoder().decode(msg);
    expect(decoded).toBe(
      ['aura-system-update-v1', 'dev_owner_1', '0123456789abcdef0123456789abcdef', 'apply', 'v0.5.0', SAMPLE_SHA256].join('\x00'),
    );
  });

  it('injects web client headers, detects server version drift, and emits 426 upgrade drift', async () => {
    const seenHeaders: Array<{ platform: string | null; version: string | null }> = [];
    let callIdx = 0;

    vi.stubGlobal(
      'fetch',
      vi.fn(async (_input: RequestInfo | URL, init?: RequestInit) => {
        const hdrs = new Headers(init?.headers);
        seenHeaders.push({
          platform: hdrs.get('X-Aura-Client-Platform'),
          version: hdrs.get('X-Aura-Client-Version'),
        });
        callIdx += 1;
        if (callIdx === 1) {
          return new Response(JSON.stringify({ ok: true }), {
            status: 200,
            headers: {
              'Content-Type': 'application/json',
              'X-Aura-Server-Version': 'v0.4.0',
              'X-Aura-Api-Level': '1',
            },
          });
        }
        if (callIdx === 2) {
          return new Response(JSON.stringify({ ok: true }), {
            status: 200,
            headers: {
              'Content-Type': 'application/json',
              'X-Aura-Server-Version': 'v0.5.0',
              'X-Aura-Api-Level': '1',
            },
          });
        }
        return new Response(
          JSON.stringify({
            error: { code: 'client_upgrade_required', message: 'Please reload Aura Web.' },
            min_version: '2.0.0',
            current_version: '1.0.0',
            platform: 'web',
            download_url: '',
          }),
          {
            status: 426,
            headers: { 'Content-Type': 'application/json' },
          },
        );
      }),
    );

    const bridge = new WebRuntimeBridge();
    const events: ServerVersionDriftEvent[] = [];
    bridge.onServerVersionDrift((e) => events.push(e));

    await bridge.request('/v1/app/system/capabilities');
    await bridge.request('/v1/app/system/capabilities');
    await expect(bridge.request('/v1/app/sessions')).rejects.toThrow(AuraApiError);

    expect(seenHeaders).toEqual([
      { platform: WEB_CLIENT_PLATFORM, version: WEB_CLIENT_VERSION },
      { platform: WEB_CLIENT_PLATFORM, version: WEB_CLIENT_VERSION },
      { platform: WEB_CLIENT_PLATFORM, version: WEB_CLIENT_VERSION },
    ]);
    expect(events).toHaveLength(2);
    expect(events[0].reason).toBe('server_updated');
    expect(events[0].previousVersion).toBe('v0.4.0');
    expect(events[0].currentVersion).toBe('v0.5.0');
    expect(events[1].reason).toBe('upgrade_required');
    expect(events[1].platform).toBe('web');
  });

  it('signs system_update challenges with signature field on both Web P-256 and Tauri bridges', async () => {
    await generateAndStoreDeviceKey();
    const webBridge = new WebRuntimeBridge();
    const webProof = (await webBridge.signUnlockChallenge({
      domain: 'system_update',
      deviceId: 'dev_web_1',
      nonce: '0123456789abcdef0123456789abcdef',
      action: 'apply',
      targetVersion: 'v0.5.0',
      targetSha256: SAMPLE_SHA256,
    })) as ConfigUnlockProof & { signature_b64?: string };

    expect(webProof.nonce).toBe('0123456789abcdef0123456789abcdef');
    expect(webProof.sig_format).toBe('p1363');
    expect(typeof webProof.signature).toBe('string');
    expect((webProof.signature || '').length).toBeGreaterThan(10);
    expect(webProof.signature_b64).toBeUndefined();

    const invoked: Array<{ cmd: string; args?: Record<string, unknown> }> = [];
    const tauriBridge = new TauriRuntimeBridge({
      invoke: async <T,>(cmd: string, args?: Record<string, unknown>): Promise<T> => {
        invoked.push({ cmd, args });
        if (cmd === 'profiles_list') {
          return { active_profile_id: 'prof_1', profiles: [] } as T;
        }
        return {
          nonce: '0123456789abcdef0123456789abcdef',
          sig_format: 'ed25519',
          signature_b64: 'dGF1cmlzaWc=',
        } as T;
      },
    });
    const tauriProof = (await tauriBridge.signUnlockChallenge({
      domain: 'system_update',
      deviceId: 'dev_desk_1',
      nonce: '0123456789abcdef0123456789abcdef',
      action: 'rollback',
      targetVersion: 'v0.4.0',
      targetSha256: BACKUP_SHA256,
    })) as ConfigUnlockProof & { signature_b64?: string };

    expect(tauriProof.signature).toBe('dGF1cmlzaWc=');
    expect(tauriProof.signature_b64).toBeUndefined();
    const signCall = invoked.find((c) => c.cmd === 'sign_unlock_challenge');
    expect(signCall?.args?.challenge).toEqual({
      domain: 'aura-system-update-v1',
      device_id: 'dev_desk_1',
      nonce: '0123456789abcdef0123456789abcdef',
      action: 'rollback',
      target_version: 'v0.4.0',
      target_sha256: BACKUP_SHA256,
    });
  });
});

describe('ServerUpdatePanel hosting modes, 1-click update, and rollback', () => {
  it('supports 1-click update, live progress, and rollback on systemd_binary without internal jargon', async () => {
    const bridge = new TestBridge((path, options) => {
      if (path === '/v1/app/system/capabilities') {
        return {
          server_version: 'v0.4.0',
          server_commit: 'aaa1111',
          server_built: '2026-12-20T00:00:00Z',
          server_profile: 'native-linux',
          api_level: 1,
          min_client_version: { web: '1.0.0' },
          update_mode: 'systemd_binary',
          update_supported: true,
          update_guidance: '',
          features: ['selfupdate.v1'],
          client_compat: { status: 'ok', download_url: '' },
        };
      }
      if (path.startsWith('/v1/app/system/update/check')) {
        return {
          update_mode: 'systemd_binary',
          update_supported: true,
          update_guidance: '',
          current_version: 'v0.4.0',
          current_commit: 'aaa1111',
          latest_version: 'v0.5.0',
          latest_commit: 'bbb2222',
          target_tag: 'v0.5.0',
          asset_name: 'aura-linux-amd64.tar.gz',
          sha256: SAMPLE_SHA256,
          release_notes: 'Faster cold start and reliability improvements.',
          update_available: true,
          signature_verified: true,
          rollback_available: true,
          rollback_target_version: 'v0.3.9',
          rollback_target_sha256: BACKUP_SHA256,
          available_backups: [{ version: 'v0.3.9', sha256: BACKUP_SHA256 }],
        };
      }
      if (path === '/v1/app/system/update/status') {
        return { state: 'idle', progress_pct: 0, rollback_available: true };
      }
      if (path === '/v1/app/system/update/challenge') {
        const body = JSON.parse(String(options.body || '{}')) as {
          action: 'apply' | 'rollback';
          target_version: string;
          sha256: string;
        };
        return {
          nonce: '0123456789abcdef0123456789abcdef',
          domain: 'aura-system-update-v1',
          device_id: 'dev_owner_1',
          action: body.action,
          target_version: body.target_version,
          target_sha256: body.sha256,
          expires_at: '2026-12-24T12:00:00Z',
        };
      }
      if (path === '/v1/app/system/update/apply') {
        return {
          job_id: 'job_apply_1',
          action: 'apply',
          state: 'downloading',
          target_version: 'v0.5.0',
          started_at: '2026-12-24T12:00:00Z',
        };
      }
      if (path === '/v1/app/system/update/rollback') {
        return {
          job_id: 'job_rb_1',
          action: 'rollback',
          state: 'backing_up',
          target_version: 'v0.3.9',
          started_at: '2026-12-24T12:01:00Z',
        };
      }
      return {};
    });

    const client = new AuraWorkspaceClient(bridge);
    const { rerender, container } = render(
      <ServerUpdatePanel client={client} deviceId="dev_owner_1" latestSystemUpdateFrame={null} />,
    );

    await waitFor(() => expect(screen.getByTestId('server-update-available-card')).toBeInTheDocument());
    expect(screen.getByText(/Faster cold start/)).toBeInTheDocument();
    expect(container.textContent).not.toContain('systemd_binary');
    expect(container.textContent).not.toContain('aura-system-update-v1');
    expect(container.textContent).not.toContain('api_level');

    fireEvent.click(screen.getByTestId('server-update-now-btn'));
    await waitFor(() => expect(screen.getByTestId('server-update-confirm-modal')).toBeInTheDocument());
    fireEvent.click(screen.getByTestId('server-update-confirm-submit'));

    await waitFor(() => expect(screen.getByTestId('server-update-progress')).toBeInTheDocument());
    expect(bridge.signCalls[0]).toMatchObject({
      domain: 'system_update',
      action: 'apply',
      targetVersion: 'v0.5.0',
      targetSha256: SAMPLE_SHA256,
    });
    const applyReq = bridge.requests.find((r) => r.path === '/v1/app/system/update/apply');
    expect(applyReq?.options.headers?.['Idempotency-Key']).toBeTruthy();

    const progressFrame: HubFrame = {
      stream: 'system',
      type: 'system.update.progress',
      payload: {
        job_id: 'job_apply_1',
        action: 'apply',
        state: 'backing_up',
        previous_version: 'v0.4.0',
        target_version: 'v0.5.0',
        progress_pct: 55,
        message: 'Backing up database',
      },
    };
    rerender(<ServerUpdatePanel client={client} deviceId="dev_owner_1" latestSystemUpdateFrame={progressFrame} />);
    await waitFor(() => expect(screen.getByText(/Creating safety backup/)).toBeInTheDocument());

    const completedFrame: HubFrame = {
      stream: 'system',
      type: 'system.update.completed',
      payload: {
        job_id: 'job_apply_1',
        action: 'apply',
        state: 'succeeded',
        previous_version: 'v0.4.0',
        current_version: 'v0.5.0',
      },
    };
    rerender(<ServerUpdatePanel client={client} deviceId="dev_owner_1" latestSystemUpdateFrame={completedFrame} />);
    await waitFor(() => expect(screen.getByText(/completed successfully/i)).toBeInTheDocument());

    fireEvent.click(screen.getByTestId('server-rollback-btn-v0.3.9'));
    await waitFor(() => expect(screen.getByTestId('server-update-confirm-modal')).toBeInTheDocument());
    fireEvent.click(screen.getByTestId('server-update-confirm-submit'));

    await waitFor(() =>
      expect(bridge.requests.some((r) => r.path === '/v1/app/system/update/rollback')).toBe(true),
    );
    expect(bridge.signCalls[1]).toMatchObject({
      domain: 'system_update',
      action: 'rollback',
      targetVersion: 'v0.3.9',
      targetSha256: BACKUP_SHA256,
    });
  });

  it('renders honest guidance for desktop_sidecar, container, unsupported, and non-owner users', async () => {
    const onOpenDesktop = vi.fn();
    const makePanel = (
      mode: string,
      opts?: {
        forbidden?: boolean;
        checkFails?: boolean;
        bridgeMode?: 'web' | 'tauri';
        withDesktopCallback?: boolean;
      },
    ) => {
      const bridge = new TestBridge((path) => {
        if (opts?.forbidden && path.startsWith('/v1/app/system/update/check')) {
          throw new AuraApiError(403, 'forbidden', 'owner required');
        }
        if (opts?.checkFails && path.startsWith('/v1/app/system/update/check')) {
          throw new AuraApiError(502, 'selfupdate_network_failed', 'Unable to reach GitHub releases');
        }
        if (path === '/v1/app/system/capabilities') {
          return {
            server_version: 'v0.4.0',
            server_commit: 'aaa1111',
            server_built: '2026-12-20T00:00:00Z',
            server_profile: 'core',
            api_level: 1,
            min_client_version: { web: '1.0.0' },
            update_mode: mode,
            update_supported: mode === 'systemd_binary',
            update_guidance: '',
            features: [],
            client_compat: { status: 'ok', download_url: '' },
          };
        }
        if (path.startsWith('/v1/app/system/update/check')) {
          return {
            update_mode: mode,
            update_supported: mode === 'systemd_binary',
            update_guidance: '',
            current_version: 'v0.4.0',
            current_commit: 'aaa1111',
            latest_version: 'v0.5.0',
            latest_commit: 'bbb2222',
            target_tag: 'v0.5.0',
            asset_name: '',
            sha256: SAMPLE_SHA256,
            release_notes: '',
            update_available: true,
            signature_verified: true,
            rollback_available: false,
          };
        }
        return { state: 'idle', progress_pct: 0, rollback_available: false };
      }, opts?.bridgeMode || 'web');
      const rendered = render(
        <ServerUpdatePanel
          client={new AuraWorkspaceClient(bridge)}
          onOpenDesktopUpdates={opts?.withDesktopCallback ? onOpenDesktop : undefined}
        />,
      );
      return { ...rendered, bridge };
    };

    const desktopInBrowser = makePanel('desktop_sidecar', { bridgeMode: 'web' });
    await waitFor(() => expect(screen.getByTestId('server-update-desktop-managed')).toBeInTheDocument());
    expect(screen.queryByTestId('server-update-now-btn')).not.toBeInTheDocument();
    expect(screen.queryByTestId('server-update-open-desktop-btn')).not.toBeInTheDocument();
    expect(screen.queryByTestId('server-update-check-btn')).not.toBeInTheDocument();
    expect(desktopInBrowser.bridge.requests.some((r) => r.path.startsWith('/v1/app/system/update/check'))).toBe(false);
    expect(desktopInBrowser.container.textContent).not.toContain('desktop_sidecar');
    cleanup();

    const desktopInTauri = makePanel('desktop_sidecar', { bridgeMode: 'tauri', withDesktopCallback: true });
    await waitFor(() => expect(screen.getByTestId('server-update-desktop-managed')).toBeInTheDocument());
    expect(desktopInTauri.bridge.requests.some((r) => r.path.startsWith('/v1/app/system/update/check'))).toBe(false);
    fireEvent.click(screen.getByTestId('server-update-open-desktop-btn'));
    expect(onOpenDesktop).toHaveBeenCalledTimes(1);
    cleanup();

    makePanel('container');
    await waitFor(() => expect(screen.getByTestId('server-update-container-guidance')).toBeInTheDocument());
    expect(screen.getByTestId('server-update-manual-command').textContent).toBe(
      'docker compose pull && docker compose up -d',
    );
    expect(screen.getByTestId('server-update-readonly-badge')).toHaveTextContent('v0.5.0');
    expect(screen.queryByTestId('server-update-now-btn')).not.toBeInTheDocument();
    cleanup();

    makePanel('unsupported');
    await waitFor(() => expect(screen.getByTestId('server-update-cli-guidance')).toBeInTheDocument());
    expect(screen.getByTestId('server-update-manual-command').textContent).toBe('aura update');
    expect(screen.queryByTestId('server-update-now-btn')).not.toBeInTheDocument();
    cleanup();

    makePanel('systemd_binary', { checkFails: true });
    await waitFor(() => expect(screen.getByTestId('server-update-error')).toBeInTheDocument());
    expect(screen.queryByTestId('server-update-uptodate')).not.toBeInTheDocument();
    cleanup();

    makePanel('systemd_binary', { forbidden: true });
    await waitFor(() => expect(screen.getByTestId('server-update-owner-only')).toBeInTheDocument());
    expect(screen.getByText(/Ask the server owner to update Aura Server/i)).toBeInTheDocument();
  });

  it('resets Tauri version tracker on switchProfile and does not emit web reload drift on remote server version change', async () => {
    let callCount = 0;
    const tauriBridge = new TauriRuntimeBridge({
      invoke: async <T,>(cmd: string): Promise<T> => {
        if (cmd === 'profiles_list') {
          return { active_profile_id: 'prof_1', profiles: [] } as T;
        }
        if (cmd === 'profile_switch') {
          return undefined as T;
        }
        callCount += 1;
        if (callCount <= 2) {
          return {
            status: 200,
            headers: {
              'x-aura-server-version': callCount === 1 ? 'v0.4.0' : 'v0.5.0',
              'x-aura-api-level': '1',
            },
            body: JSON.stringify({ ok: true }),
          } as T;
        }
        return {
          status: 426,
          headers: { 'content-type': 'application/json' },
          body: JSON.stringify({
            error: { code: 'client_upgrade_required', message: 'Update Aura Desktop.' },
            min_version: '0.3.0',
            current_version: '0.1.0',
            platform: 'desktop',
            download_url: 'https://github.com/anggasct/aura/releases/latest',
          }),
        } as T;
      },
    });

    const events: ServerVersionDriftEvent[] = [];
    tauriBridge.onServerVersionDrift((e) => events.push(e));

    await tauriBridge.request('/v1/app/system/capabilities');
    await tauriBridge.switchProfile('prof_2');
    await tauriBridge.request('/v1/app/system/capabilities');
    expect(events).toHaveLength(0);

    await expect(tauriBridge.request('/v1/app/sessions')).rejects.toThrow(AuraApiError);
    expect(events).toHaveLength(1);
    expect(events[0].reason).toBe('upgrade_required');
    expect(events[0].downloadUrl).toBe('https://github.com/anggasct/aura/releases/latest');
  });

  it('closes confirmation modal and surfaces error banner when apply fails', async () => {
    const bridge = new TestBridge((path) => {
      if (path === '/v1/app/system/capabilities') {
        return {
          server_version: 'v0.4.0',
          server_commit: 'aaa1111',
          server_built: '2026-12-20T00:00:00Z',
          server_profile: 'native-linux',
          api_level: 1,
          min_client_version: { web: '1.0.0' },
          update_mode: 'systemd_binary',
          update_supported: true,
          update_guidance: '',
          features: ['selfupdate.v1'],
          client_compat: { status: 'ok', download_url: '' },
        };
      }
      if (path.startsWith('/v1/app/system/update/check')) {
        return {
          update_mode: 'systemd_binary',
          update_supported: true,
          update_guidance: '',
          current_version: 'v0.4.0',
          current_commit: 'aaa1111',
          latest_version: 'v0.5.0',
          latest_commit: 'bbb2222',
          target_tag: 'v0.5.0',
          asset_name: 'aura-linux-amd64.tar.gz',
          sha256: SAMPLE_SHA256,
          release_notes: 'Security update.',
          update_available: true,
          signature_verified: true,
          rollback_available: false,
        };
      }
      if (path === '/v1/app/system/update/status') {
        return { state: 'idle', progress_pct: 0, rollback_available: false };
      }
      if (path === '/v1/app/system/update/challenge') {
        throw new AuraApiError(409, 'selfupdate_in_progress', 'Another update is already running.');
      }
      return {};
    });

    render(<ServerUpdatePanel client={new AuraWorkspaceClient(bridge)} deviceId="dev_owner_1" />);
    await waitFor(() => expect(screen.getByTestId('server-update-now-btn')).toBeInTheDocument());
    fireEvent.click(screen.getByTestId('server-update-now-btn'));
    await waitFor(() => expect(screen.getByTestId('server-update-confirm-modal')).toBeInTheDocument());
    fireEvent.click(screen.getByTestId('server-update-confirm-submit'));

    await waitFor(() => expect(screen.queryByTestId('server-update-confirm-modal')).not.toBeInTheDocument());
    expect(screen.getByTestId('server-update-error')).toHaveTextContent('Another update is already running.');
  });

  it('shows Reload Web Workspace banner on version drift and never an app store link', async () => {
    window.history.replaceState({}, '', '/');
    const reloadSpy = vi.fn();
    Object.defineProperty(window, 'location', {
      configurable: true,
      value: { ...window.location, reload: reloadSpy },
    });

    const bridge = new TestBridge((path) => {
      if (path === '/v1/app/web/me') {
        return {
          device_id: 'dev_web_1',
          owner_id: 'owner_1',
          device_name: 'Browser',
          platform: 'web',
          capabilities: ['chat', 'config_admin'],
          csrf_token: 'csrf_1',
        };
      }
      if (path === '/v1/app/personas') return { default_agent_id: 'main', personas: [] };
      if (path.startsWith('/v1/app/sessions')) return { sessions: [], has_more: false };
      if (path.startsWith('/v1/app/projects')) return { projects: [], general_session_count: 0 };
      if (path === '/v1/app/approvals') return { approvals: [] };
      if (path === '/v1/app/clarifications') return { clarifications: [] };
      if (path === '/v1/app/canvas/panels') return { panels: [] };
      if (path === '/v1/app/node/targets') return { targets: [] };
      if (path === '/v1/app/commands') return { commands: [], groups: [] };
      return {};
    });

    const client = new AuraWorkspaceClient(bridge);
    render(<App initialClient={client} />);

    await waitFor(() => expect(bridge.requests.some((r) => r.path === '/v1/app/web/me')).toBe(true));

    bridge.emitDrift({
      reason: 'upgrade_required',
      platform: 'web',
      minVersion: '2.0.0',
      currentVersion: '1.0.0',
      downloadUrl: '',
    });

    const banner = await screen.findByTestId('web-server-version-drift-banner');
    expect(banner.textContent).not.toContain('play.google.com');
    expect(banner.textContent).not.toContain('apps.apple.com');

    fireEvent.click(screen.getByTestId('reload-web-workspace-btn'));
    expect(reloadSpy).toHaveBeenCalledTimes(1);
  });
});
