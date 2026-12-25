import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { AuraApiError, AuraWorkspaceClient } from '../api/client';
import { SettingsHub } from '../features/settings/SettingsHub';
import {
  RESTART_LATE_MESSAGE,
  RESTART_POLL_INTERVAL_MS,
  RESTART_TIMEOUT_MS,
  probeServerBootId,
  waitForServerRestart,
} from '../platform/restartWait';
import { MockRuntimeBridge } from './mockBridge';

describe('waitForServerRestart', () => {
  afterEach(() => {
    vi.useRealTimers();
  });

  it('polls every 2 seconds until boot_id changes and survives 429 and connection errors', async () => {
    vi.useFakeTimers();
    const calls: number[] = [];
    const responses: Array<() => { boot_id?: string }> = [
      () => ({ boot_id: 'boot-old' }),
      () => {
        throw new AuraApiError(429, 'rate_limited', 'too many requests');
      },
      () => {
        throw new TypeError('Failed to fetch');
      },
      () => ({ boot_id: 'boot-old' }),
      () => ({ boot_id: 'boot-new' }),
    ];

    const bridge = new MockRuntimeBridge((path) => {
      if (path.startsWith('/v1/app/identity')) {
        calls.push(Date.now());
        const next = responses.shift();
        return next ? next() : { boot_id: 'boot-new' };
      }
      throw new Error(`unexpected path: ${path}`);
    });
    const client = new AuraWorkspaceClient(bridge);

    const pending = waitForServerRestart({
      previousBootId: 'boot-old',
      probe: () => probeServerBootId(client),
    });

    await vi.advanceTimersByTimeAsync(RESTART_POLL_INTERVAL_MS * 5);
    const outcome = await pending;

    expect(outcome).toEqual({ status: 'restarted', bootId: 'boot-new' });
    expect(calls).toHaveLength(5);
    for (let i = 1; i < calls.length; i += 1) {
      expect(calls[i] - calls[i - 1]).toBe(RESTART_POLL_INTERVAL_MS);
    }
  });

  it('stops polling after 60 seconds and reports timed_out', async () => {
    vi.useFakeTimers();
    let probeCount = 0;

    const pending = waitForServerRestart({
      previousBootId: 'boot-old',
      probe: async () => {
        probeCount += 1;
        return { reachable: false, bootId: null };
      },
    });

    await vi.advanceTimersByTimeAsync(RESTART_TIMEOUT_MS);
    const outcome = await pending;

    expect(outcome).toEqual({ status: 'timed_out' });
    expect(probeCount).toBe(RESTART_TIMEOUT_MS / RESTART_POLL_INTERVAL_MS);

    await vi.advanceTimersByTimeAsync(RESTART_POLL_INTERVAL_MS * 5);
    expect(probeCount).toBe(RESTART_TIMEOUT_MS / RESTART_POLL_INTERVAL_MS);
  });

  it('shows late banner in SettingsHub after 60s and recovers when Try again is clicked', async () => {
    let currentBootId: string | 'error' | 'rate_limit' = 'boot-1';
    let identityCalls = 0;
    let pendingRestart = true;

    const bridge = new MockRuntimeBridge((path, method) => {
      if (path.startsWith('/v1/app/identity')) {
        identityCalls += 1;
        if (currentBootId === 'error') {
          throw new TypeError('Failed to fetch');
        }
        if (currentBootId === 'rate_limit') {
          throw new AuraApiError(429, 'rate_limited', 'slow down');
        }
        return {
          protocol_version: 1,
          fingerprint: 'sha256:abc',
          public_key_ed25519: 'cHVi',
          public_base_url: 'http://127.0.0.1:8285',
          nonce: '0123456789abcdef',
          signature: 'c2ln',
          boot_id: currentBootId,
        };
      }
      if (path === '/v1/app/config' && method === 'GET') {
        return {
          active_revision: 3,
          global_revision: 3,
          node_local_revision: 0,
          config_mode: 'sqlite',
          safe_mode: false,
          pending_restart: pendingRestart,
          pending_restart_fields: pendingRestart ? ['channels.app.listen_address'] : [],
          config: {},
          sources: {},
          locked: [],
          revisions_count: 3,
        };
      }
      if (path === '/v1/app/config/schema') {
        return { schema: { type: 'object', properties: {} }, etag: 'e1' };
      }
      if (path === '/v1/app/secrets' && method === 'GET') {
        return { items: [] };
      }
      if (path === '/v1/app/secrets/legacy' && method === 'GET') {
        return { count: 0, items: [] };
      }
      if (path === '/v1/app/config/challenge' && method === 'POST') {
        return {
          nonce: 'nonce-1',
          device_id: 'dev-1',
          action_kind: 'system_restart',
          base_revision: 3,
          payload_sha256: 'deadbeef',
          expires_at: '2026-12-25T00:05:00Z',
        };
      }
      if (path === '/v1/app/system/restart' && method === 'POST') {
        currentBootId = 'rate_limit';
        return { restarting: true };
      }
      if (path === '/v1/app/system/capabilities') {
        return {
          server_version: '0.1.0',
          server_commit: 'abc',
          server_built: '2026-12-25',
          server_profile: 'core',
          api_level: 2,
          min_client_version: {},
          update_mode: 'unsupported',
          hosting: { mode: 'unsupported', reason: '' },
          compat: { status: 'ok', download_url: '' },
        };
      }
      return {};
    });

    const client = new AuraWorkspaceClient(bridge);
    render(<SettingsHub client={client} initialSection="appearance" />);

    await waitFor(() => {
      expect(screen.getByTestId('restart-required-banner')).toBeInTheDocument();
    });

    fireEvent.click(screen.getByRole('button', { name: /Restart Daemon/i }));

    await waitFor(() => {
      expect(screen.getByRole('button', { name: /Verify & Confirm/i })).toBeInTheDocument();
    });

    vi.useFakeTimers();

    await act(async () => {
      fireEvent.click(screen.getByRole('button', { name: /Verify & Confirm/i }));
      await vi.advanceTimersByTimeAsync(10);
    });

    expect(identityCalls).toBe(1);
    expect(screen.getByRole('button', { name: /Restart Daemon/i })).toBeDisabled();

    await act(async () => {
      await vi.advanceTimersByTimeAsync(RESTART_POLL_INTERVAL_MS * 2);
    });
    currentBootId = 'error';

    await act(async () => {
      await vi.advanceTimersByTimeAsync(RESTART_TIMEOUT_MS);
    });

    const lateBanner = screen.getByTestId('restart-late-banner');
    expect(lateBanner).toHaveTextContent(RESTART_LATE_MESSAGE);
    expect(screen.getByRole('button', { name: /Restart Daemon/i })).not.toBeDisabled();
    const tryAgainBtn = screen.getByRole('button', { name: /Try again/i });
    expect(tryAgainBtn).toBeInTheDocument();

    const callsAtTimeout = identityCalls;
    await act(async () => {
      await vi.advanceTimersByTimeAsync(RESTART_POLL_INTERVAL_MS * 3);
    });
    expect(identityCalls).toBe(callsAtTimeout);

    currentBootId = 'boot-2';
    pendingRestart = false;

    await act(async () => {
      fireEvent.click(tryAgainBtn);
      await vi.advanceTimersByTimeAsync(RESTART_POLL_INTERVAL_MS);
    });

    expect(screen.queryByTestId('restart-late-banner')).not.toBeInTheDocument();
    expect(screen.getByText(/Aura is back/i)).toBeInTheDocument();
  });
});
