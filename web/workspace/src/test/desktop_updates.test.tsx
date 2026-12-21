import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { AuraWorkspaceClient } from '../api/client';
import type { ConfigDocumentResponse } from '../api/types';
import { SettingsHub } from '../features/settings/SettingsHub';
import type { DesktopUpdateChannel, DesktopVerifiedUpdate } from '../platform/bridge';
import { MockRuntimeBridge } from './mockBridge';

function makeSettingsDoc(): ConfigDocumentResponse {
  return {
    active_revision: 1,
    global_revision: 1,
    node_local_revision: 0,
    config_mode: 'ui',
    safe_mode: false,
    pending_restart: false,
    pending_restart_fields: [],
    etag: '"rev-1"',
    config: {
      models: { definitions: {} },
      model_routes: {},
      agents: { definitions: [] },
    },
    provenance: {},
  };
}

function makeSettingsRoutes(path: string): unknown {
  if (path === '/v1/app/config') return makeSettingsDoc();
  if (path === '/v1/app/config/schema') return { type: 'object', properties: {} };
  if (path === '/v1/app/secrets') return { secrets: [] };
  if (path === '/v1/app/secrets/legacy') return { count: 0, items: [] };
  if (path.startsWith('/v1/app/config/revisions')) return { revisions: [] };
  if (path === '/v1/app/webauthn/credentials') return { credentials: [] };
  if (path === '/v1/app/avatars/profiles') return { profiles: [] };
  return {};
}

describe('Desktop signed auto-update UX in SettingsHub', () => {
  it('hides Desktop update controls completely in browser Web mode', async () => {
    const checkSpy = vi.fn();
    const bridge = new MockRuntimeBridge((path) => makeSettingsRoutes(path), {
      mode: 'web',
      checkForUpdate: checkSpy,
    });
    const client = new AuraWorkspaceClient(bridge);

    render(<SettingsHub client={client} />);

    await waitFor(() => {
      expect(screen.getByTestId('settings-hub')).toBeInTheDocument();
    });
    expect(screen.queryByTestId('desktop-update-panel')).not.toBeInTheDocument();
    expect(screen.queryByTestId('desktop-update-banner')).not.toBeInTheDocument();
    expect(checkSpy).not.toHaveBeenCalled();
  });

  it('supports stable/preview channel toggle, update banner, confirmation modal, and live progress', async () => {
    const previewUpdate: DesktopVerifiedUpdate = {
      version: '0.2.1-preview.12',
      url: 'https://github.com/anggasct/aura/releases/download/desktop-latest/aura-desktop-linux-x64.AppImage',
      pub_date: '2026-12-21T00:00:00Z',
      notes: 'Signed preview build with sidecar lifecycle hardening.',
      channel: 'preview',
      verified: true,
    };

    const checkedChannels: DesktopUpdateChannel[] = [];
    let resolveInstall: ((value: { version: string; url: string; installed: boolean }) => void) | null = null;
    const installSpy = vi.fn(
      (_channel?: DesktopUpdateChannel) =>
        new Promise<{ version: string; url: string; installed: boolean }>((resolve) => {
          resolveInstall = resolve;
        }),
    );

    const bridge = new MockRuntimeBridge((path) => makeSettingsRoutes(path), {
      mode: 'tauri',
      checkForUpdate: async (channel) => {
        checkedChannels.push(channel);
        return {
          supported: true,
          channel,
          update: channel === 'preview' ? previewUpdate : null,
        };
      },
      installUpdate: installSpy,
    });
    const client = new AuraWorkspaceClient(bridge);

    render(<SettingsHub client={client} />);

    await waitFor(() => {
      expect(screen.getByTestId('desktop-update-panel')).toBeInTheDocument();
      expect(screen.getByText('Up to date')).toBeInTheDocument();
    });
    expect(checkedChannels).toEqual(['stable']);
    expect(screen.queryByTestId('desktop-update-banner')).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Preview' }));

    await waitFor(() => {
      expect(screen.getByTestId('desktop-update-banner')).toBeInTheDocument();
    });
    expect(checkedChannels).toEqual(['stable', 'preview']);
    expect(screen.getByText('v0.2.1-preview.12')).toBeInTheDocument();
    expect(screen.getByText('Signed')).toBeInTheDocument();
    expect(installSpy).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole('button', { name: /Review & Install/i }));
    expect(screen.getByTestId('desktop-update-modal')).toBeInTheDocument();
    expect(screen.getByText(/Signed preview build with sidecar lifecycle hardening\./i)).toBeInTheDocument();
    expect(installSpy).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole('button', { name: /Confirm & Install Update/i }));
    await waitFor(() => {
      expect(installSpy).toHaveBeenCalledWith('preview');
    });

    act(() => {
      bridge.emitUpdateProgress({
        downloaded_bytes: 5 * 1024 * 1024,
        total_bytes: 10 * 1024 * 1024,
        phase: 'downloading',
      });
    });

    const bar = screen.getByRole('progressbar', { name: 'Update download progress' });
    expect(bar).toHaveAttribute('aria-valuenow', '50');
    expect(screen.getByText(/5\.0 MB \/ 10\.0 MB \(50%\)/)).toBeInTheDocument();

    act(() => {
      bridge.emitUpdateProgress({
        downloaded_bytes: 10 * 1024 * 1024,
        total_bytes: 10 * 1024 * 1024,
        phase: 'stopping_sidecar',
      });
    });
    expect(screen.getByText(/Stopping local Aura sidecar cleanly/i)).toBeInTheDocument();

    act(() => {
      bridge.emitUpdateProgress({
        downloaded_bytes: 10 * 1024 * 1024,
        total_bytes: 10 * 1024 * 1024,
        phase: 'restarting',
      });
    });
    expect(screen.getByText(/Restarting Aura Desktop/i)).toBeInTheDocument();

    await act(async () => {
      resolveInstall?.({
        version: previewUpdate.version,
        url: previewUpdate.url,
        installed: true,
      });
    });
  });

  it('surfaces check and install errors clearly without crashing', async () => {
    let failCheck = true;
    const stableUpdate: DesktopVerifiedUpdate = {
      version: '0.2.0',
      url: 'https://github.com/anggasct/aura/releases/download/v0.2.0/aura-desktop-windows-x64-setup.exe',
      pub_date: '2026-12-21T00:00:00Z',
      notes: 'Stable release',
      channel: 'stable',
      verified: true,
    };

    const bridge = new MockRuntimeBridge((path) => makeSettingsRoutes(path), {
      mode: 'tauri',
      checkForUpdate: async (channel) => {
        if (failCheck) {
          throw new Error('signed update check failed');
        }
        return { supported: true, channel, update: stableUpdate };
      },
      installUpdate: async () => {
        throw new Error('signed update download or installation failed');
      },
    });
    const client = new AuraWorkspaceClient(bridge);

    render(<SettingsHub client={client} />);

    await waitFor(() => {
      expect(screen.getByTestId('desktop-update-error')).toBeInTheDocument();
    });
    expect(screen.getByText('signed update check failed')).toBeInTheDocument();

    failCheck = false;
    fireEvent.click(screen.getByRole('button', { name: 'Check for Updates' }));

    await waitFor(() => {
      expect(screen.getByTestId('desktop-update-banner')).toBeInTheDocument();
    });
    fireEvent.click(screen.getByRole('button', { name: /Review & Install/i }));
    fireEvent.click(screen.getByRole('button', { name: /Confirm & Install Update/i }));

    await waitFor(() => {
      expect(screen.getByText('signed update download or installation failed')).toBeInTheDocument();
    });
    expect(screen.getByRole('button', { name: 'Cancel' })).not.toBeDisabled();
    expect(screen.queryByRole('progressbar', { name: 'Update download progress' })).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: /Retry Install/i })).not.toBeDisabled();
  });

  it('clears stale progress on transient install failure and retries cleanly without re-checking', async () => {
    const stableUpdate: DesktopVerifiedUpdate = {
      version: '0.2.2',
      url: 'https://github.com/anggasct/aura/releases/download/v0.2.2/aura-desktop-windows-x64-setup.exe',
      pub_date: '2026-12-21T00:00:00Z',
      notes: 'Retry resilience test',
      channel: 'stable',
      verified: true,
    };

    const checkSpy = vi.fn(async (channel: DesktopUpdateChannel) => ({
      supported: true,
      channel,
      update: stableUpdate,
    }));
    let attempt = 0;
    const installSpy = vi.fn(async () => {
      attempt += 1;
      if (attempt === 1) {
        throw new Error('signed update download or verification failed');
      }
      return {
        version: stableUpdate.version,
        url: stableUpdate.url,
        installed: true,
      };
    });

    const bridge = new MockRuntimeBridge((path) => makeSettingsRoutes(path), {
      mode: 'tauri',
      checkForUpdate: checkSpy,
      installUpdate: installSpy,
    });
    const client = new AuraWorkspaceClient(bridge);

    render(<SettingsHub client={client} />);

    await waitFor(() => {
      expect(screen.getByTestId('desktop-update-banner')).toBeInTheDocument();
    });
    expect(checkSpy).toHaveBeenCalledTimes(1);

    fireEvent.click(screen.getByRole('button', { name: /Review & Install/i }));
    fireEvent.click(screen.getByRole('button', { name: /Confirm & Install Update/i }));

    await waitFor(() => {
      expect(screen.getByText('signed update download or verification failed')).toBeInTheDocument();
    });
    expect(screen.queryByRole('progressbar', { name: 'Update download progress' })).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: /Retry Install/i }));

    await waitFor(() => {
      expect(installSpy).toHaveBeenCalledTimes(2);
    });
    expect(checkSpy).toHaveBeenCalledTimes(1);
    expect(screen.queryByText('signed update download or verification failed')).not.toBeInTheDocument();
  });

  it('ignores stale check responses when switching channels rapidly', async () => {
    type CheckRes = { supported: boolean; channel: DesktopUpdateChannel; update: DesktopVerifiedUpdate | null };
    let resolveStable: ((res: CheckRes) => void) | null = null;
    let resolvePreview: ((res: CheckRes) => void) | null = null;

    const stableUpdate: DesktopVerifiedUpdate = {
      version: '0.2.0',
      url: 'https://github.com/anggasct/aura/releases/download/v0.2.0/aura-desktop-linux-x64.AppImage',
      pub_date: '2026-12-21T00:00:00Z',
      notes: 'Stale stable update',
      channel: 'stable',
      verified: true,
    };
    const previewUpdate: DesktopVerifiedUpdate = {
      version: '0.2.1-preview.42',
      url: 'https://github.com/anggasct/aura/releases/download/desktop-latest/aura-desktop-linux-x64.AppImage',
      pub_date: '2026-12-21T00:00:00Z',
      notes: 'Current preview update',
      channel: 'preview',
      verified: true,
    };

    const bridge = new MockRuntimeBridge((path) => makeSettingsRoutes(path), {
      mode: 'tauri',
      checkForUpdate: (channel) =>
        new Promise<CheckRes>((resolve) => {
          if (channel === 'stable') {
            resolveStable = resolve;
          } else {
            resolvePreview = resolve;
          }
        }),
    });
    const client = new AuraWorkspaceClient(bridge);

    render(<SettingsHub client={client} />);

    await waitFor(() => {
      expect(resolveStable).not.toBeNull();
    });

    fireEvent.click(screen.getByRole('button', { name: 'Preview' }));

    await waitFor(() => {
      expect(resolvePreview).not.toBeNull();
    });

    await act(async () => {
      resolvePreview?.({ supported: true, channel: 'preview', update: previewUpdate });
    });

    await waitFor(() => {
      expect(screen.getByText('v0.2.1-preview.42')).toBeInTheDocument();
    });

    await act(async () => {
      resolveStable?.({ supported: true, channel: 'stable', update: stableUpdate });
    });

    expect(screen.getByText('v0.2.1-preview.42')).toBeInTheDocument();
    expect(screen.queryByText('v0.2.0')).not.toBeInTheDocument();
  });
});
