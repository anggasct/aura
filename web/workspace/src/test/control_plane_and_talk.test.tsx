import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { AuraWorkspaceClient } from '../api/client';
import { TalkDrawer } from '../components/TalkDrawer';
import { OperationsHubScreen } from '../features/ops/OperationsHubScreen';
import { ActionReviewerRuntimePanel } from '../features/settings/ActionReviewerRuntimePanel';
import { SettingsHub } from '../features/settings/SettingsHub';
import { MockRuntimeBridge } from './mockBridge';

describe('Control Plane Multi-Model CRUD, Operations Hub & Full-Duplex Talk Mode', () => {
  it('supports + Add Model CRUD, fallbacks, spend caps, Test Connection, Restart Banner, and Control Plane tabs', async () => {
    const bridge = new MockRuntimeBridge((path, method) => {
      if (path === '/v1/app/config') {
        return {
          active_revision: 4,
          global_revision: 3,
          node_local_revision: 1,
          config_mode: 'ui',
          safe_mode: false,
          pending_restart: true,
          pending_restart_fields: ['security.sandbox_mode'],
          etag: '"rev-4"',
          config: {
            models: {
              definitions: {
                primary: { provider: 'anthropic', model: 'claude-sonnet-4-5', api_key_ref: 'vault://anthropic_api_key' },
              },
            },
            model_routes: {
              default: { candidates: ['primary'] },
              auxiliary: { candidates: ['primary'] },
            },
            usage: { daily_budget_micros: 15_000_000, monthly_budget_micros: 200_000_000 },
            agents: { definitions: [{ id: 'aura', name: 'Aura', soul: 'Calm assistant', limits: { budget_tokens: 16000 } }] },
          },
          provenance: {},
        };
      }
      if (path === '/v1/app/config/schema') {
        return { properties: { models: { 'x-aura-tier': 1, 'x-aura-group': 'models' } } };
      }
      if (path === '/v1/app/secrets') {
        return {
          secrets: [
            {
              name: 'anthropic_api_key',
              configured: true,
              fingerprint: 'fp_123',
              key_version: 1,
              mesh_scope: 'global',
              updated_at: '2026-12-20T08:00:00Z',
              updated_by: 'owner',
            },
          ],
        };
      }
      if (path === '/v1/app/config/revisions?limit=50') {
        return { revisions: [] };
      }
      if (path === '/v1/app/webauthn/credentials') {
        return { credentials: [] };
      }
      if (path === '/v1/app/config/test-connection' && method === 'POST') {
        return { ok: true, status: 200, latency_ms: 48 };
      }
      if (path === '/v1/app/config/validate' && method === 'POST') {
        return {
          valid: true,
          tier_required: 1,
          biometric_required: false,
          restart_required: false,
          canonical_patch_sha256: 'a'.repeat(64),
          diff: [],
        };
      }
      if (path === '/v1/app/config/apply' && method === 'POST') {
        return {
          revision: 5,
          active_revision: 5,
          global_revision: 4,
          node_local_revision: 1,
          tier_applied: 1,
          restart_required: false,
          pending_restart: false,
          pending_restart_fields: [],
          biometric_verified: false,
          reloaded_subsystems: ['models'],
        };
      }
      if (path === '/v1/app/config/export' && method === 'GET') {
        return 'models:\n  definitions: {}\n';
      }
      return {};
    });

    const client = new AuraWorkspaceClient(bridge);
    render(<SettingsHub client={client} initialSection="models" />);

    await waitFor(() => expect(screen.getByTestId('models-screen')).toBeInTheDocument());
    expect(screen.getByTestId('restart-required-banner')).toBeInTheDocument();

    fireEvent.click(screen.getByTestId('connect-discover-anthropic'));
    await waitFor(() => expect(screen.getByText(/Connected · 48ms/i)).toBeInTheDocument());

    fireEvent.change(screen.getByLabelText('Custom Model ID for Anthropic'), {
      target: { value: 'claude-haiku-4-5' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'Use as Primary' }));

    await waitFor(() => expect(bridge.calls.some((c) => c.path === '/v1/app/config/apply')).toBe(true));
    const applyCall = bridge.calls.find((c) => c.path === '/v1/app/config/apply');
    expect(applyCall?.body).toMatchObject({
      patch: {
        models: {
          definitions: {
            anthropic_claude_haiku_4_5: expect.objectContaining({
              provider: 'anthropic',
              model: 'claude-haiku-4-5',
            }),
          },
        },
        model_routes: {
          default: { candidates: ['anthropic_claude_haiku_4_5', 'primary'] },
        },
      },
    });

    fireEvent.click(screen.getByRole('button', { name: 'All Settings' }));
    await waitFor(() => expect(screen.getByRole('button', { name: /Export YAML/i })).toBeInTheDocument());
  });

  it('operates Operations Hub (Schedules, Workflows, Goals, Active Nodes, Desktop Panic) and Action Reviewer', async () => {
    const bridge = new MockRuntimeBridge((path, method) => {
      if (path === '/v1/app/reviewer/pause' && method === 'POST') return { paused: true };
      if (path === '/v1/app/operations/cron.list') {
        return { data: { rows: [{ id: 'cron_1', name: 'daily-briefing', schedule: '0 8 * * *', state: 'active' }] } };
      }
      if (path === '/v1/app/operations/workflow.runs') {
        return { data: { rows: [{ id: 'wf_1', definition: 'wf-nightly', status: 'succeeded' }] } };
      }
      if (path === '/v1/app/operations/goals.list') {
        return { data: { rows: [{ id: 'goal_1', title: 'Ship Unified Workspace', status: 'active' }] } };
      }
      if (path === '/v1/app/node/targets') {
        return {
          targets: [
            {
              device_id: 'dev_exec_1',
              name: 'MacBook Pro',
              device_role: 'executor',
              os_platform: 'macos',
              online: true,
              remote_exec_enabled: true,
              panic_halted: false,
              sandbox_posture: 'host_os_core',
              workspaces: [
                {
                  workspace_alias: 'aura',
                  label: 'Aura Repo',
                  root_path: '/Users/dev/aura',
                  read_only: false,
                  sandbox_posture: 'host_os_core',
                  owner_enabled: true,
                },
              ],
            },
          ],
        };
      }
      return {};
    });
    const client = new AuraWorkspaceClient(bridge);
    const onPanic = vi.fn(async () => undefined);

    const { unmount } = render(<ActionReviewerRuntimePanel client={client} deviceId="dev_1" />);
    fireEvent.click(screen.getByTestId('reviewer-pause-btn'));
    await waitFor(() => expect(screen.getByText('Action Reviewer paused.')).toBeInTheDocument());
    unmount();

    render(
      <OperationsHubScreen
        client={client}
        me={{
          device_id: 'dev_1',
          owner_id: 'owner_1',
          device_name: 'Laptop',
          platform: 'web',
          capabilities: ['chat', 'approvals'],
          profile: 'exec-linux',
          mesh_status: {
            enabled: true,
            role: 'standby',
            node_name: 'laptop-1',
            is_leader: false,
            fencing_epoch: 7,
            peer_count: 2,
          },
        }}
        initialTab="schedules"
        activeSessionId="main/app/s1"
        onDesktopPanic={onPanic}
      />,
    );

    await waitFor(() => expect(screen.getByText('daily-briefing')).toBeInTheDocument());

    fireEvent.click(screen.getByRole('tab', { name: 'Workflows' }));
    await waitFor(() => expect(screen.getByText('wf-nightly')).toBeInTheDocument());

    fireEvent.click(screen.getByRole('tab', { name: 'Goals' }));
    await waitFor(() => expect(screen.getByText('Ship Unified Workspace')).toBeInTheDocument());

    fireEvent.click(screen.getByRole('tab', { name: /Active Nodes/i }));
    await waitFor(() => expect(screen.getByText('MacBook Pro')).toBeInTheDocument());
    expect(screen.getByText('host_os_core')).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: /Emergency Desktop Stop/i }));
    await waitFor(() => expect(onPanic).toHaveBeenCalledTimes(1));
  });

  it('sends talk.start, talk.barge_in, talk.end and binary audio frames in Talk Mode', async () => {
    const sentFrames: Array<{ stream: string; type: string }> = [];
    const sentBinary: Uint8Array[] = [];
    const fakeTrack = { stop: vi.fn() };
    Object.defineProperty(navigator, 'mediaDevices', {
      configurable: true,
      value: {
        getUserMedia: vi.fn(async () => ({ getTracks: () => [fakeTrack] })),
      },
    });
    class FakeAudioContext {
      currentTime = 0;
      destination = {};
      createMediaStreamSource() {
        return { connect: vi.fn() };
      }
      close = vi.fn(async () => undefined);
    }
    vi.stubGlobal('AudioContext', FakeAudioContext);

    const transport = {
      sendFrame: (f: { stream?: string; type: string }) => sentFrames.push({ stream: String(f.stream), type: f.type }),
      sendBinary: (b: Uint8Array) => sentBinary.push(b),
      close: vi.fn(),
      getResumeState: () => ({ hubEpoch: 'ep', lastWSSeq: 1 }),
    };

    const { rerender } = render(
      <TalkDrawer
        open
        sessionId="main/app/s1"
        wsStatus="connected"
        transport={transport}
        transcripts={[{ id: '1', role: 'user', text: 'Hello Aura' }]}
        inboundAudioFrame={null}
        onClose={vi.fn()}
      />,
    );

    fireEvent.click(screen.getByRole('button', { name: /Start Talk Session/i }));
    await waitFor(() => expect(sentFrames.some((f) => f.stream === 'audio' && f.type === 'talk.start')).toBe(true));

    rerender(
      <TalkDrawer
        open
        sessionId="main/app/s1"
        wsStatus="connected"
        transport={transport}
        transcripts={[{ id: '1', role: 'user', text: 'Hello Aura' }]}
        inboundAudioFrame={null}
        talkStartedEvent={{
          id: 'started-1',
          talkId: 'talk_1',
          sessionId: 'main/app/s1',
          mode: 'two_way',
          effectiveStt: 'server',
          effectiveTts: 'server',
        }}
        onClose={vi.fn()}
      />,
    );
    await waitFor(() => expect(screen.getByRole('button', { name: 'Barge-In' })).toBeInTheDocument());

    fireEvent.click(screen.getByRole('button', { name: 'Barge-In' }));
    expect(sentFrames.some((f) => f.stream === 'audio' && f.type === 'talk.barge_in')).toBe(true);

    fireEvent.click(screen.getByRole('button', { name: /End Talk/i }));
    expect(sentFrames.some((f) => f.stream === 'audio' && f.type === 'talk.end')).toBe(true);
    expect(sentBinary.length).toBeGreaterThanOrEqual(1);
    expect(sentBinary[0][0]).toBe(0x10);

    vi.unstubAllGlobals();
  });
});
