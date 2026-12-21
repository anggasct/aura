import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { App } from '../App';
import { AuraWorkspaceClient } from '../api/client';
import type { DesktopProfile } from '../api/types';
import { MockRuntimeBridge } from './mockBridge';

function makeDesktopWorkspaceRoutes(deviceName: () => string) {
  return (path: string) => {
    if (path === '/v1/app/web/me') {
      return {
        device_id: 'dev_desktop_1',
        owner_id: 'owner_1',
        device_name: deviceName(),
        platform: 'linux',
        capabilities: ['chat', 'approvals', 'canvas', 'voice', 'config_admin'],
        profile: 'local',
        safe_mode: false,
      };
    }
    if (path === '/v1/app/personas') {
      return { default_agent_id: 'main', personas: [{ id: 'main', name: 'Aura' }] };
    }
    if (path === '/v1/app/sessions') {
      return { sessions: [] };
    }
    if (path === '/v1/app/approvals') {
      return { approvals: [] };
    }
    if (path === '/v1/app/clarifications') {
      return { clarifications: [] };
    }
    if (path === '/v1/app/canvas/panels') {
      return { panels: [] };
    }
    if (path === '/v1/app/commands') {
      return { commands: [], groups: [] };
    }
    if (path === '/v1/app/nodes/targets') {
      return { targets: [] };
    }
    if (path === '/v1/app/projects') {
      return { projects: [] };
    }
    return {};
  };
}

describe('Tauri Desktop profile switch and disconnect flow', () => {
  afterEach(() => {
    window.history.replaceState({}, '', '/');
    vi.restoreAllMocks();
  });

  it('replaces Web cookie logout with Desktop profile switch/disconnect and never traps user on Web /login', async () => {
    const profiles: DesktopProfile[] = [
      {
        id: 'local_dev',
        name: 'Local Workstation',
        mode: 'local',
        base_url: 'http://127.0.0.1:8285',
        device_role: 'companion',
      },
      {
        id: 'home_station',
        name: 'Home Station',
        mode: 'remote',
        base_url: 'https://aura.example.com',
        device_role: 'executor_node',
      },
    ];
    let activeName = 'Local Workstation';
    const disconnectSpy = vi.fn(async () => profiles);
    const switchSpy = vi.fn(async (profileId: string) => {
      const target = profiles.find((p) => p.id === profileId);
      if (target) {
        activeName = target.name;
      }
    });

    const bridge = new MockRuntimeBridge(makeDesktopWorkspaceRoutes(() => activeName), {
      mode: 'tauri',
      listProfiles: async () => profiles,
      switchProfile: switchSpy,
      disconnectProfile: disconnectSpy,
    });
    const client = new AuraWorkspaceClient(bridge);

    render(<App initialClient={client} />);

    await waitFor(() => {
      expect(screen.getByTestId('workspace-shell')).toBeInTheDocument();
    });
    expect(screen.queryByRole('button', { name: 'Sign out' })).not.toBeInTheDocument();

    fireEvent.click(screen.getByTestId('desktop-disconnect-btn'));

    await waitFor(() => {
      expect(screen.getByTestId('desktop-profile-connect-screen')).toBeInTheDocument();
    });
    expect(disconnectSpy).toHaveBeenCalledWith({ clearCredentials: false });
    expect(bridge.calls.some((c) => c.path === '/v1/app/web/logout')).toBe(false);
    expect(screen.queryByTestId('login-screen')).not.toBeInTheDocument();

    await waitFor(() => {
      expect(screen.getByTestId('switch-profile-btn-home_station')).toBeInTheDocument();
    });
    fireEvent.click(screen.getByTestId('switch-profile-btn-home_station'));

    await waitFor(() => {
      expect(screen.getByTestId('workspace-shell')).toBeInTheDocument();
    });
    expect(switchSpy).toHaveBeenCalledWith('home_station');
    expect(screen.getByText('Home Station')).toBeInTheDocument();
  });

  it('renders Desktop profile connect view instead of Web cookie LoginScreen on /login and /pair routes in Tauri mode', async () => {
    window.history.replaceState({}, '', '/pair');
    const profiles: DesktopProfile[] = [
      {
        id: 'default',
        name: 'Primary Station',
        mode: 'remote',
        base_url: 'https://aura.example.com',
      },
    ];
    const bridge = new MockRuntimeBridge(makeDesktopWorkspaceRoutes(() => 'Primary Station'), {
      mode: 'tauri',
      listProfiles: async () => profiles,
    });
    const client = new AuraWorkspaceClient(bridge);

    render(<App initialClient={client} />);

    await waitFor(() => {
      expect(screen.getByTestId('desktop-profile-connect-screen')).toBeInTheDocument();
    });
    expect(screen.queryByTestId('login-screen')).not.toBeInTheDocument();
    expect(bridge.calls.some((c) => c.path === '/v1/app/web/qr-login/start')).toBe(false);
  });

  it('pairs a remote station into a dedicated remote profile without clobbering existing local profiles and switches before reconnecting', async () => {
    const profiles: DesktopProfile[] = [
      {
        id: 'local_dev',
        name: 'Local Workstation',
        mode: 'local',
        base_url: 'http://127.0.0.1:8285',
        device_role: 'companion',
      },
    ];
    let activeProfileId = 'local_dev';
    const order: string[] = [];

    const upsertSpy = vi.fn(
      async (input: { id: string; name: string; mode: 'local' | 'remote' | 'hybrid'; base_url: string }) => {
        order.push(`upsert:${input.id}`);
        const created: DesktopProfile = {
          id: input.id,
          name: input.name,
          mode: input.mode,
          base_url: input.base_url,
        };
        const existingIdx = profiles.findIndex((p) => p.id === input.id);
        if (existingIdx >= 0) {
          profiles[existingIdx] = created;
        } else {
          profiles.push(created);
        }
        return created;
      },
    );
    const pairSpy = vi.fn(
      async (input: { profile_id: string; base_url: string; setup_code: string; device_name: string }) => {
        order.push(`pair:${input.profile_id}`);
        return {
          profile_id: input.profile_id,
          device_id: 'dev_remote_99',
          server_fingerprint: 'sha256:' + 'a'.repeat(64),
          paired: true,
        };
      },
    );
    const switchSpy = vi.fn(async (profileId: string) => {
      order.push(`switch:${profileId}`);
      activeProfileId = profileId;
    });
    const disconnectSpy = vi.fn(async () => [...profiles]);

    const routes = makeDesktopWorkspaceRoutes(() => {
      order.push(`getMe:${activeProfileId}`);
      return profiles.find((p) => p.id === activeProfileId)?.name || 'Unknown';
    });
    const bridge = new MockRuntimeBridge(routes, {
      mode: 'tauri',
      listProfiles: async () => [...profiles],
      upsertProfile: upsertSpy,
      pairRemoteStation: pairSpy,
      switchProfile: switchSpy,
      disconnectProfile: disconnectSpy,
    });
    const client = new AuraWorkspaceClient(bridge);

    render(<App initialClient={client} />);

    await waitFor(() => {
      expect(screen.getByTestId('workspace-shell')).toBeInTheDocument();
    });
    fireEvent.click(screen.getByTestId('desktop-disconnect-btn'));

    await waitFor(() => {
      expect(screen.getByTestId('desktop-profile-connect-screen')).toBeInTheDocument();
    });
    order.length = 0;

    fireEvent.click(screen.getByTestId('toggle-desktop-pair-btn'));
    fireEvent.change(screen.getByLabelText('Station URL'), {
      target: { value: 'https://remote.aura.example/' },
    });
    fireEvent.change(screen.getByLabelText('Pairing Setup Code'), {
      target: { value: 'PAIR-9999' },
    });
    fireEvent.change(screen.getByLabelText('Desktop Device Name'), {
      target: { value: 'Work Laptop' },
    });
    fireEvent.click(screen.getByRole('button', { name: /Pair & Connect/i }));

    await waitFor(() => {
      expect(screen.getByTestId('workspace-shell')).toBeInTheDocument();
    });

    expect(upsertSpy).toHaveBeenCalledTimes(1);
    const upserted = upsertSpy.mock.calls[0][0];
    expect(upserted.id).not.toBe('local_dev');
    expect(upserted.id).toBe('remote-remote-aura-example');
    expect(upserted.mode).toBe('remote');
    expect(upserted.base_url).toBe('https://remote.aura.example');

    expect(pairSpy).toHaveBeenCalledWith({
      profile_id: 'remote-remote-aura-example',
      base_url: 'https://remote.aura.example',
      setup_code: 'PAIR-9999',
      device_name: 'Work Laptop',
    });
    expect(switchSpy).toHaveBeenCalledWith('remote-remote-aura-example');

    expect(profiles.find((p) => p.id === 'local_dev')).toMatchObject({
      id: 'local_dev',
      mode: 'local',
      base_url: 'http://127.0.0.1:8285',
    });
    expect(order.slice(0, 4)).toEqual([
      'upsert:remote-remote-aura-example',
      'pair:remote-remote-aura-example',
      'switch:remote-remote-aura-example',
      'getMe:remote-remote-aura-example',
    ]);
  });
});
