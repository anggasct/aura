import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { AuraWorkspaceClient } from '../api/client';
import type { ConfigDocumentResponse, PairCodeResponse, RelayStatusResponse } from '../api/types';
import { RemoteAccessSettingsPanel } from '../features/settings/RemoteAccessSettingsPanel';
import { SettingsHub } from '../features/settings/SettingsHub';
import { MockRuntimeBridge } from './mockBridge';

function makeConfigDoc(overrides?: {
  revision?: number;
  relayEnabled?: boolean;
  relayUrl?: string;
  allowedPublicRelay?: boolean;
  publicBaseUrl?: string;
}): ConfigDocumentResponse {
  const rev = overrides?.revision ?? 4;
  return {
    active_revision: rev,
    global_revision: rev,
    node_local_revision: 1,
    config_mode: 'ui',
    safe_mode: false,
    pending_restart: false,
    pending_restart_fields: [],
    etag: `"rev-${rev}"`,
    config: {
      channels: {
        app: {
          enabled: true,
          public_base_url: overrides?.publicBaseUrl ?? 'http://127.0.0.1:8285',
          relay: {
            enabled: overrides?.relayEnabled ?? false,
            url: overrides?.relayUrl ?? '',
            allowed_public_relay: overrides?.allowedPublicRelay ?? true,
          },
        },
      },
    },
    provenance: {},
  };
}

describe('Remote Access Encrypted Relay Settings & Mobile QR Pairing', () => {
  it('validates custom wss:// URLs, disables Pair Mobile until saved, maps real biometric_always reasons in PasskeyModal, and hot-saves', async () => {
    const validateBodies: Array<Record<string, unknown>> = [];
    const applyBodies: Array<Record<string, unknown>> = [];
    let currentDoc = makeConfigDoc({ revision: 5, relayEnabled: false, relayUrl: '', allowedPublicRelay: true });
    let currentStatus: RelayStatusResponse = {
      enabled: false,
      state: 'disabled',
      active_clients: 0,
    };

    const bridge = new MockRuntimeBridge(
      (path, method, body) => {
        if (path === '/v1/app/config' && method === 'GET') {
          return currentDoc;
        }
        if (path === '/v1/app/relay/status' && method === 'GET') {
          return currentStatus;
        }
        if (path === '/v1/app/config/validate' && method === 'POST') {
          validateBodies.push((body || {}) as Record<string, unknown>);
          return {
            valid: true,
            tier_required: 1,
            biometric_required: true,
            biometric_reasons: [
              'biometric_always:channels.app.relay.enabled',
              'biometric_always:channels.app.relay.url',
              'biometric_always:channels.app.relay.allowed_public_relay',
            ],
            restart_required: false,
            canonical_patch_sha256: 'e'.repeat(64),
            diff: [],
          };
        }
        if (path === '/v1/app/config/challenge' && method === 'POST') {
          return {
            nonce: 'r'.repeat(32),
            domain: 'aura-config-apply-v1',
            device_id: 'dev_desktop_1',
            action_kind: 'config_apply',
            base_revision: 5,
            payload_sha256: 'e'.repeat(64),
            expires_at: '2026-12-24T18:00:00Z',
          };
        }
        if (path === '/v1/app/config/apply' && method === 'POST') {
          const payload = (body || {}) as Record<string, unknown>;
          applyBodies.push(payload);
          currentDoc = makeConfigDoc({
            revision: 6,
            relayEnabled: true,
            relayUrl: 'wss://relay.selfhosted.example',
            allowedPublicRelay: false,
          });
          currentStatus = {
            enabled: true,
            state: 'connected',
            relay_url: 'wss://relay.selfhosted.example',
            route_id: 'abcdefghijklmnopqrstuvwxyz234567',
            active_clients: 0,
            last_connected_at: '2026-12-24T17:30:00Z',
          };
          return {
            revision: 6,
            active_revision: 6,
            global_revision: 5,
            node_local_revision: 2,
            tier_applied: 1,
            restart_required: false,
            pending_restart: false,
            pending_restart_fields: [],
            biometric_verified: true,
            reloaded_subsystems: ['app_relay'],
          };
        }
        return {};
      },
      {
        mode: 'tauri',
        getActiveProfile: async () => ({
          id: 'local_1',
          name: 'This Computer',
          mode: 'local',
          base_url: 'http://127.0.0.1:8285',
        }),
      },
    );

    const { container } = render(
      <SettingsHub client={new AuraWorkspaceClient(bridge)} initialSection="remote_access" deviceId="dev_desktop_1" />,
    );

    await waitFor(() => expect(screen.getByTestId('settings-revision-meta')).toBeInTheDocument());
    await waitFor(() => expect(screen.getByTestId('settings-remote-access-panel')).toBeInTheDocument());
    expect(screen.getByTestId('remote-access-status-pill')).toHaveTextContent('Off');
    expect(screen.getByTestId('remote-access-toggle')).toHaveAttribute('aria-checked', 'false');
    expect(screen.getByTestId('remote-access-pair-mobile-btn')).toBeDisabled();
    expect(screen.getByTestId('remote-access-pair-disabled-hint')).toHaveTextContent(
      'Turn on and save Mobile Access via Encrypted Relay below before pairing your phone.',
    );

    fireEvent.click(screen.getByTestId('remote-access-toggle'));
    expect(screen.getByTestId('remote-access-toggle')).toHaveAttribute('aria-checked', 'true');
    expect(screen.getByTestId('remote-access-pair-mobile-btn')).toBeDisabled();
    expect(screen.getByTestId('remote-access-pair-disabled-hint')).toHaveTextContent(
      'Save your Remote Access changes before generating a new QR code.',
    );

    fireEvent.click(screen.getByTestId('remote-access-mode-custom'));
    const urlInput = screen.getByTestId('remote-access-url-input');
    fireEvent.change(urlInput, { target: { value: 'ws://relay.selfhosted.example' } });
    fireEvent.click(screen.getByTestId('remote-access-save-btn'));

    expect(screen.getByTestId('remote-access-validation-error')).toHaveTextContent(/wss:\/\//i);
    expect(validateBodies).toHaveLength(0);
    expect(applyBodies).toHaveLength(0);

    fireEvent.change(urlInput, { target: { value: 'wss://relay.selfhosted.example' } });
    fireEvent.click(screen.getByTestId('remote-access-save-btn'));

    await waitFor(() => expect(screen.getByTestId('trusted-passkey-modal')).toBeInTheDocument());
    const modal = screen.getByTestId('trusted-passkey-modal');
    expect(modal).toHaveTextContent('Enable encrypted mobile relay');
    expect(modal).toHaveTextContent('Relay server address');
    expect(modal).toHaveTextContent('Public relay setting');
    expect(container.textContent || '').not.toContain('biometric_always');
    expect(container.textContent || '').not.toContain('channels.app.relay');

    expect(screen.queryByRole('button', { name: 'Save & Restart' })).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Verify & Confirm' }));

    await waitFor(() => expect(applyBodies).toHaveLength(1));
    expect(validateBodies[0].mesh_scope).toBe('node_local');
    expect(applyBodies[0].mesh_scope).toBe('node_local');
    expect(applyBodies[0].restart_after_apply).toBeUndefined();
    expect(applyBodies[0].patch).toEqual({
      channels: {
        app: {
          relay: {
            enabled: true,
            url: 'wss://relay.selfhosted.example',
            allowed_public_relay: false,
          },
        },
      },
    });

    await waitFor(() =>
      expect(screen.getByTestId('remote-access-status-pill')).toHaveTextContent('Connected · E2EE Verified'),
    );
    await waitFor(() => expect(screen.getByTestId('remote-access-pair-mobile-btn')).not.toBeDisabled());
  });

  it('keeps Save disabled on clean preset mount and syncs public preset selection cleanly', async () => {
    const applied: Array<Record<string, unknown>> = [];
    let statusCalls = 0;
    const bridge = new MockRuntimeBridge((path, method) => {
      if (path === '/v1/app/relay/status' && method === 'GET') {
        statusCalls += 1;
        return { enabled: false, state: 'disabled', active_clients: 0 };
      }
      return {};
    });

    render(
      <RemoteAccessSettingsPanel
        client={new AuraWorkspaceClient(bridge)}
        doc={makeConfigDoc({ relayEnabled: false, relayUrl: '', allowedPublicRelay: true })}
        publicRelayPresets={[
          { id: 'us', label: 'US East', url: 'wss://us.relay.example.com' },
          { id: 'eu', label: 'EU Central', url: 'wss://eu.relay.example.com' },
        ]}
        onApplyPatch={async (patch) => {
          applied.push(patch);
          return true;
        }}
      />,
    );

    await waitFor(() => expect(screen.getByTestId('remote-access-public-preset-select')).toBeInTheDocument());
    expect(screen.getByTestId('remote-access-save-btn')).toBeDisabled();
    expect(screen.getByTestId('remote-access-public-preset-select')).toHaveValue('wss://us.relay.example.com');

    fireEvent.click(screen.getByTestId('remote-access-mode-custom'));
    fireEvent.change(screen.getByTestId('remote-access-url-input'), {
      target: { value: 'wss://custom.relay.example.com' },
    });
    fireEvent.click(screen.getByTestId('remote-access-mode-public'));
    expect(screen.getByTestId('remote-access-public-preset-select')).toHaveValue('wss://us.relay.example.com');

    fireEvent.click(screen.getByTestId('remote-access-toggle'));
    fireEvent.change(screen.getByTestId('remote-access-public-preset-select'), {
      target: { value: 'wss://eu.relay.example.com' },
    });
    const callsBeforeSave = statusCalls;
    fireEvent.click(screen.getByTestId('remote-access-save-btn'));

    await waitFor(() => expect(applied).toHaveLength(1));
    expect(applied[0]).toEqual({
      channels: {
        app: {
          relay: {
            enabled: true,
            url: 'wss://eu.relay.example.com',
            allowed_public_relay: true,
          },
        },
      },
    });
    await waitFor(() => expect(statusCalls).toBe(callsBeforeSave + 1));
  });

  it('transitions live status pills across connected, paused, and reconnecting, and auto-polls until connected', async () => {
    vi.useFakeTimers();
    try {
      let pollCount = 0;
      let status: RelayStatusResponse = {
        enabled: true,
        state: 'connected',
        relay_url: 'wss://relay.example.com',
        route_id: 'abcdefghijklmnopqrstuvwxyz234567',
        active_clients: 2,
        last_connected_at: '2026-12-24T17:00:00Z',
      };
      const postCalls: string[] = [];

      const bridge = new MockRuntimeBridge((path, method) => {
        if (path === '/v1/app/relay/status' && method === 'GET') {
          if (status.state === 'reconnecting') {
            pollCount += 1;
            if (pollCount >= 2) {
              status = {
                ...status,
                state: 'connected',
                active_clients: 1,
              };
            }
          }
          return status;
        }
        if (path === '/v1/app/relay/disconnect' && method === 'POST') {
          postCalls.push(path);
          status = {
            ...status,
            state: 'paused',
            active_clients: 0,
          };
          return { disconnected: true, state: 'paused', closed_sessions: 2 };
        }
        if (path === '/v1/app/relay/reconnect' && method === 'POST') {
          postCalls.push(path);
          pollCount = 0;
          status = {
            ...status,
            state: 'reconnecting',
            active_clients: 0,
          };
          return { reconnecting: true, state: 'reconnecting' };
        }
        return {};
      });

      const onNotice = vi.fn();
      render(
        <RemoteAccessSettingsPanel
          client={new AuraWorkspaceClient(bridge)}
          doc={makeConfigDoc({ relayEnabled: true, relayUrl: 'wss://relay.example.com', allowedPublicRelay: true })}
          onApplyPatch={async () => true}
          onNotice={onNotice}
        />,
      );

      await act(async () => {
        await Promise.resolve();
      });
      expect(screen.getByTestId('remote-access-status-pill')).toHaveTextContent('Connected · E2EE Verified');
      expect(screen.getByTestId('remote-access-active-clients')).toHaveTextContent('2 connected mobiles');

      await act(async () => {
        fireEvent.click(screen.getByTestId('remote-access-pause-btn'));
        await Promise.resolve();
      });
      expect(screen.getByTestId('remote-access-status-pill')).toHaveTextContent('Paused');
      expect(postCalls).toEqual(['/v1/app/relay/disconnect']);
      expect(screen.getByTestId('remote-access-active-clients')).toHaveTextContent('0 connected mobiles');

      await act(async () => {
        fireEvent.click(screen.getByTestId('remote-access-resume-btn'));
        await Promise.resolve();
      });
      expect(screen.getByTestId('remote-access-status-pill')).toHaveTextContent('Reconnecting…');
      expect(postCalls).toEqual(['/v1/app/relay/disconnect', '/v1/app/relay/reconnect']);

      await act(async () => {
        await vi.advanceTimersByTimeAsync(2500);
      });
      expect(screen.getByTestId('remote-access-status-pill')).toHaveTextContent('Connected · E2EE Verified');
      expect(screen.getByTestId('remote-access-active-clients')).toHaveTextContent('1 connected mobile');
    } finally {
      vi.useRealTimers();
    }
  });

  it('opens 1-click Pair Mobile modal using .modal-panel, honest transport badges, paused resume banner, QR fallback, and zero jargon', async () => {
    const relayUri =
      'aura://pair?v=1&code=7492-3819&fp=sha256:0123456789abcdef&url=https://route123.relay.aura.internal&relay=wss://relay.example.com&route=route123&rpk=AAECAwQFBgcICQoLDA0ODxAREhMUFRYXGBkaGxwdHh8&role=companion&mesh=0';
    const loopbackUri =
      'aura://pair?v=1&code=1122-3344&fp=sha256:0123456789abcdef&url=http://127.0.0.1:8285&role=companion&mesh=0';
    let currentUri = relayUri;
    let transportMode: PairCodeResponse['transport_mode'] = 'relay';
    let relayState: RelayStatusResponse['state'] = 'paused';
    const pairRequests: Array<Record<string, unknown>> = [];
    const reconnectCalls: string[] = [];

    const bridge = new MockRuntimeBridge(
      (path, method, body) => {
        if (path === '/v1/app/relay/status' && method === 'GET') {
          return {
            enabled: true,
            state: relayState,
            relay_url: 'wss://relay.example.com',
            active_clients: relayState === 'connected' ? 1 : 0,
          };
        }
        if (path === '/v1/app/relay/reconnect' && method === 'POST') {
          reconnectCalls.push(path);
          relayState = 'connected';
          return { reconnecting: true, state: 'reconnecting' };
        }
        if (path === '/v1/app/pair/code' && method === 'POST') {
          pairRequests.push((body || {}) as Record<string, unknown>);
          return {
            code: '7492-3819',
            uri: currentUri,
            cli_command: "aura node pair --role companion --uri '...'",
            requested_role: 'companion',
            include_mesh: false,
            fingerprint: 'sha256:0123456789abcdef',
            expires_at: new Date(Date.now() + 300_000).toISOString(),
            relay_url: transportMode === 'direct' ? undefined : 'wss://relay.example.com',
            relay_route_id: transportMode === 'direct' ? undefined : 'route123',
            transport_mode: transportMode,
          };
        }
        return {};
      },
      {
        mode: 'tauri',
        getActiveProfile: async () => ({
          id: 'local_desktop',
          name: 'Local Desktop',
          mode: 'local',
          base_url: 'http://127.0.0.1:8285',
        }),
      },
    );

    const { container } = render(
      <RemoteAccessSettingsPanel
        client={new AuraWorkspaceClient(bridge)}
        doc={makeConfigDoc({ relayEnabled: true, relayUrl: 'wss://relay.example.com' })}
        onApplyPatch={async () => true}
      />,
    );

    await waitFor(() => expect(screen.getByTestId('remote-access-availability-notice')).toBeInTheDocument());
    expect(screen.getByTestId('remote-access-availability-notice')).toHaveTextContent(
      'Your computer must stay awake and online while you use Aura on your phone. For 24/7 availability, pair with a home server or VPS.',
    );

    fireEvent.click(screen.getByTestId('remote-access-pair-mobile-btn'));

    await waitFor(() => expect(screen.getByTestId('pair-mobile-qr-modal')).toBeInTheDocument());
    expect(container.querySelector('.modal-panel')).not.toBeNull();
    expect(container.querySelector('.modal-card')).toBeNull();
    expect(screen.getByTestId('pair-mobile-paused-warning')).toBeInTheDocument();

    fireEvent.click(screen.getByTestId('pair-mobile-resume-btn'));
    await waitFor(() => expect(reconnectCalls).toEqual(['/v1/app/relay/reconnect']));
    await waitFor(() => expect(screen.queryByTestId('pair-mobile-paused-warning')).not.toBeInTheDocument());

    await waitFor(() => expect(screen.getByTestId('remote-access-pair-qr-svg')).toBeInTheDocument());
    expect(pairRequests).toEqual([{ requested_role: 'companion', include_mesh: false }]);
    expect(screen.getByTestId('remote-access-pair-qr-svg')).toHaveAttribute('data-pair-uri', relayUri);
    expect(screen.getByTestId('remote-access-pair-code')).toHaveTextContent('7492-3819');
    expect(screen.getByTestId('remote-access-pair-transport-badge')).toHaveTextContent('End-to-End Encrypted Relay');

    const visibleText = container.textContent || '';
    for (const forbidden of [
      'channels.app.relay',
      'biometric_always',
      'ReloadHot',
      'BiometricAlways',
      'TierHot',
      'MeshScopeNodeLocal',
      'route_id',
      'canonical_patch_sha256',
      'base_revision',
    ]) {
      expect(visibleText).not.toContain(forbidden);
    }

    transportMode = 'hybrid';
    fireEvent.click(screen.getByRole('button', { name: 'Generate New Code' }));
    await waitFor(() =>
      expect(screen.getByTestId('remote-access-pair-transport-badge')).toHaveTextContent(
        'Direct HTTPS + Relay Fallback',
      ),
    );

    transportMode = 'direct';
    currentUri = loopbackUri;
    fireEvent.click(screen.getByRole('button', { name: 'Generate New Code' }));
    await waitFor(() =>
      expect(screen.getByTestId('remote-access-pair-transport-badge')).toHaveTextContent(
        'Local Network Only (Not Reachable Over Cellular)',
      ),
    );

    currentUri = '';
    fireEvent.click(screen.getByRole('button', { name: 'Generate New Code' }));
    await waitFor(() => expect(screen.getByTestId('remote-access-pair-qr-fallback')).toBeInTheDocument());
  });

  it('hides the desktop sleep availability notice when connected to a remote VPS server', async () => {
    const bridge = new MockRuntimeBridge(
      (path, method) => {
        if (path === '/v1/app/relay/status' && method === 'GET') {
          return { enabled: false, state: 'disabled', active_clients: 0 };
        }
        return {};
      },
      {
        mode: 'web',
      },
    );

    render(
      <RemoteAccessSettingsPanel
        client={new AuraWorkspaceClient(bridge)}
        doc={makeConfigDoc({ publicBaseUrl: 'https://aura.example.com' })}
        onApplyPatch={async () => true}
      />,
    );

    await waitFor(() => expect(screen.getByTestId('remote-access-status-pill')).toHaveTextContent('Off'));
    expect(screen.queryByTestId('remote-access-availability-notice')).not.toBeInTheDocument();
    expect(screen.getByTestId('remote-access-pair-mobile-btn')).not.toBeDisabled();
  });
});
