import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { AuraWorkspaceClient } from '../api/client';
import type { AstralPermissionKind } from '../api/types';
import { App } from '../App';
import {
  AstralOverlayHud,
  OVERLAY_DWELL_DELAY_MS,
  OVERLAY_STATE_EVENT,
  type OverlayHudState,
} from '../features/astral/AstralOverlayHud';
import { SettingsHub } from '../features/settings/SettingsHub';
import { MockRuntimeBridge } from './mockBridge';

describe('Aura Astral Overlay HUD & End-User Onboarding', () => {
  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
    window.localStorage.clear();
  });

  it('renders Guide highlights, Co-Pilot cursor, 32/48dp pill, reduced-motion, surface split, error handling, and >= 500ms anti-clickjacking dwell delay', async () => {
    vi.useFakeTimers();
    const origMatchMedia = window.matchMedia;
    window.matchMedia = vi.fn().mockImplementation((query: string) => ({
      matches: query.includes('prefers-reduced-motion'),
      media: query,
      onchange: null,
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
      addListener: vi.fn(),
      removeListener: vi.fn(),
      dispatchEvent: vi.fn(),
    }));

    const invoked: Array<{ sessionId: string; action: string; approvalId?: string }> = [];
    const guideState: OverlayHudState = {
      session_id: 'sess_guide_1',
      mode: 'guide',
      visible: true,
      highlights: [{ rect: { x: 100, y: 120, width: 240, height: 48 }, label: 'Click Submit' }],
      banner_text: 'Aura Guide active',
      physical_mouse_hook_supported: false,
    };

    try {
      const { rerender } = render(
        <AstralOverlayHud
          initialState={guideState}
          onActionInvoke={(payload) => {
            invoked.push(payload);
          }}
        />,
      );

      const stage = screen.getByTestId('astral-overlay-stage');
      expect(stage).toHaveAttribute('data-reduced-motion', 'true');
      expect(screen.getByTestId('astral-highlight-0')).toHaveTextContent('Click Submit');
      expect(screen.getByTestId('astral-wayland-disclosure')).toHaveTextContent('Press Ctrl+Alt+Esc to stop');
      expect(screen.queryByTestId('astral-virtual-cursor')).not.toBeInTheDocument();

      const pill = screen.getByTestId('astral-status-pill');
      expect(pill).toHaveAttribute('data-pill-height', '32');
      expect(pill).toHaveAttribute('data-controls-armed', 'false');

      const stopBtn = screen.getByRole('button', { name: 'Stop' });
      expect(stopBtn).toBeDisabled();

      act(() => {
        vi.advanceTimersByTime(OVERLAY_DWELL_DELAY_MS - 50);
      });
      expect(stopBtn).toBeDisabled();

      act(() => {
        vi.advanceTimersByTime(50);
      });
      expect(pill).toHaveAttribute('data-controls-armed', 'true');
      expect(stopBtn).not.toBeDisabled();

      await act(async () => {
        fireEvent.click(stopBtn);
      });
      expect(invoked).toEqual([{ sessionId: 'sess_guide_1', action: 'stop', approvalId: undefined }]);

      const copilotApprovalState: OverlayHudState = {
        session_id: 'sess_copilot_2',
        mode: 'copilot',
        visible: true,
        cursor: { x: 420, y: 310, visible: true, clicking: true },
        highlights: [],
        banner_text: 'Aura Co-Pilot waiting for review',
        pending_approval_id: 'apr_99',
        pending_approval_summary: 'Click Send Email in Mail',
        pending_target_rect: { x: 400, y: 290, width: 140, height: 36 },
        physical_mouse_hook_supported: true,
      };

      act(() => {
        window.dispatchEvent(new CustomEvent(OVERLAY_STATE_EVENT, { detail: copilotApprovalState }));
      });

      expect(screen.getByTestId('astral-virtual-cursor')).toHaveAttribute('data-clicking', 'true');
      expect(screen.getByTestId('astral-approval-target-rect')).toBeInTheDocument();
      expect(screen.getByTestId('astral-status-pill')).toHaveAttribute('data-pill-height', '48');

      const reviewBtn = screen.getByRole('button', { name: 'Review & Approve' });
      expect(reviewBtn).toBeDisabled();

      act(() => {
        vi.advanceTimersByTime(OVERLAY_DWELL_DELAY_MS);
      });
      expect(reviewBtn).not.toBeDisabled();

      await act(async () => {
        fireEvent.click(reviewBtn);
      });
      expect(invoked[1]).toEqual({
        sessionId: 'sess_copilot_2',
        action: 'focus_approval',
        approvalId: 'apr_99',
      });
      expect(invoked.some((entry) => entry.action === 'approve')).toBe(false);

      rerender(
        <AstralOverlayHud
          surface="canvas"
          initialState={{ ...copilotApprovalState, cursor: { x: 10, y: 20, visible: false, clicking: false } }}
        />,
      );
      expect(screen.queryByTestId('astral-status-pill')).not.toBeInTheDocument();
      expect(screen.queryByTestId('astral-virtual-cursor')).not.toBeInTheDocument();
      expect(screen.getByTestId('astral-approval-target-rect')).toBeInTheDocument();

      rerender(<AstralOverlayHud initialState={{ ...copilotApprovalState, visible: false }} />);
      expect(screen.queryByTestId('astral-overlay-stage')).not.toBeInTheDocument();

      rerender(
        <AstralOverlayHud
          surface="pill"
          initialState={copilotApprovalState}
          onActionInvoke={async () => {
            throw new Error('Overlay channel unavailable');
          }}
        />,
      );
      act(() => {
        vi.advanceTimersByTime(OVERLAY_DWELL_DELAY_MS);
      });
      await act(async () => {
        fireEvent.click(screen.getByRole('button', { name: 'Pause' }));
      });
      expect(screen.getByTestId('astral-pill-error')).toHaveTextContent('Overlay channel unavailable');
    } finally {
      window.matchMedia = origMatchMedia;
    }
  });

  it('works for default Local Engine profiles (device_role=companion), requires app selection, and commits cleanly without swallowing policy errors', async () => {
    const openedSettings: AstralPermissionKind[] = [];
    const applyBodies: Array<Record<string, unknown>> = [];
    const policyBodies: Array<Record<string, unknown>> = [];

    const bridge = new MockRuntimeBridge(
      (path, method, body) => {
        if (path === '/v1/app/config' && method === 'GET') {
          return {
            active_revision: 12,
            global_revision: 12,
            node_local_revision: 0,
            config_mode: 'ui',
            safe_mode: false,
            pending_restart: false,
            pending_restart_fields: [],
            etag: '"rev-12"',
            config: {
              desktop: { enabled: false, live_node: { enabled: false } },
              talk: { realtime: { vision_enabled: false } },
            },
            provenance: {},
          };
        }
        if (path === '/v1/app/config/validate' && method === 'POST') {
          return {
            valid: true,
            tier_required: 2,
            biometric_required: true,
            biometric_reasons: ['desktop.live_node.enabled'],
            restart_required: true,
            restart_fields: ['desktop.enabled', 'desktop.live_node.enabled'],
            canonical_patch_sha256: 'd'.repeat(64),
            diff: [
              {
                path: 'desktop.enabled',
                pointer: '/desktop/enabled',
                before: false,
                after: true,
                tier: 2,
                biometric: 'always',
                reload: 'restart',
              },
            ],
          };
        }
        if (path === '/v1/app/config/challenge' && method === 'POST') {
          return {
            nonce: 'e'.repeat(32),
            domain: 'aura-config-apply-v1',
            device_id: 'dev_local_1',
            action_kind: 'config_apply',
            base_revision: 12,
            payload_sha256: 'd'.repeat(64),
            expires_at: '2026-12-24T12:00:00Z',
          };
        }
        if (path === '/v1/app/config/apply' && method === 'POST') {
          applyBodies.push((body || {}) as Record<string, unknown>);
          const restarting = Boolean((body as Record<string, unknown>)?.restart_after_apply);
          return {
            revision: 13,
            active_revision: 13,
            global_revision: 13,
            node_local_revision: 0,
            tier_applied: 2,
            restart_required: true,
            pending_restart: true,
            pending_restart_fields: ['desktop.enabled'],
            biometric_verified: true,
            restarting,
          };
        }
        if (path === '/v1/app/desktop/nodes/dev_local_1/policy' && method === 'POST') {
          policyBodies.push((body || {}) as Record<string, unknown>);
          return {
            state: 'pending_approval',
            device_id: 'dev_local_1',
            allowed_apps: ['com.apple.Safari'],
            owner_enabled: false,
            approval_id: 'desktop_policy:dpol_1',
            token_id: 'aprdpol_1',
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
          device_role: 'companion',
        }),
        listProfiles: async () => [
          {
            id: 'local_1',
            name: 'This Computer',
            mode: 'local',
            base_url: 'http://127.0.0.1:8285',
            device_role: 'companion',
          },
        ],
        getAstralPermissionStatus: async () => ({
          os: 'macos',
          accessibility_granted: true,
          screen_recording_granted: false,
          input_monitoring_granted: false,
          screen_unlocked: true,
          overlay_exclusion_supported: true,
          physical_mouse_hook_supported: true,
          remediation_steps: [],
        }),
        listAstralRunningApps: async () => [
          { app_id: 'com.apple.Safari', display_name: 'Safari' },
          { app_id: 'com.figma.Desktop', display_name: 'Figma' },
        ],
        openAstralPermissionSettings: async (perm) => {
          openedSettings.push(perm);
        },
        testAstralOverlayExclusion: async () => ({
          os: 'macos',
          overlay_exclusion_supported: true,
          overlay_excluded: true,
          physical_mouse_hook_supported: true,
          detail: "Aura's overlay is protected and hidden from screen captures on this system.",
        }),
      },
    );

    render(
      <SettingsHub
        client={new AuraWorkspaceClient(bridge)}
        initialSection="aura_astral"
        deviceId="dev_local_1"
      />,
    );

    await waitFor(() => expect(screen.getByTestId('aura-astral-settings')).toBeInTheDocument());
    expect(screen.queryByTestId('astral-companion-notice')).not.toBeInTheDocument();
    expect(screen.queryByTestId('astral-desktop-app-notice')).not.toBeInTheDocument();

    expect(screen.getByText('See your screen')).toBeInTheDocument();
    expect(screen.getByText('Read app buttons')).toBeInTheDocument();
    expect(screen.getByText('Control mouse & keyboard')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Refresh Apps' })).toBeInTheDocument();

    const enableBtn = screen.getByRole('button', { name: 'Enable Aura Astral' });
    expect(enableBtn).toBeDisabled();

    const openButtons = screen.getAllByRole('button', { name: 'Open System Settings' });
    fireEvent.click(openButtons[0]);
    await waitFor(() => expect(openedSettings).toEqual(['screen_recording']));

    expect(screen.getByRole('button', { name: 'Safari' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Figma' })).toBeInTheDocument();
    expect(screen.queryByText(/com\.apple\.Safari/i)).not.toBeInTheDocument();
    expect(screen.queryByText(/manifest_sha256/i)).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Safari' }));
    expect(enableBtn).not.toBeDisabled();

    fireEvent.click(screen.getByRole('button', { name: 'Test Overlay' }));
    await waitFor(() =>
      expect(screen.getByTestId('astral-overlay-test-result')).toHaveTextContent(
        'hidden from screen captures',
      ),
    );

    fireEvent.click(enableBtn);
    await waitFor(() => expect(screen.getByTestId('trusted-passkey-modal')).toBeInTheDocument());
    expect(screen.getByText('Live screen control')).toBeInTheDocument();
    expect(screen.queryByText('desktop.live node.enabled')).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Save & Restart' }));

    await waitFor(() => expect(applyBodies).toHaveLength(1));
    expect(applyBodies[0].restart_after_apply).toBe(true);
    expect(applyBodies[0].patch).toEqual({
      desktop: {
        enabled: true,
        live_node: { enabled: true },
        astral: { default_live_mode: 'guide' },
      },
      talk: { realtime: { vision_enabled: true } },
    });
    expect(policyBodies).toHaveLength(0);
    await waitFor(() =>
      expect(screen.getByTestId('astral-policy-notice')).toHaveTextContent(/Aura is restarting/i),
    );
  });

  it('shows distinct honest notices for remote Companion Desktop profiles vs regular Web browsers', async () => {
    const remoteBridge = new MockRuntimeBridge(
      (path) => {
        if (path === '/v1/app/config') {
          return {
            active_revision: 1,
            global_revision: 1,
            node_local_revision: 0,
            config_mode: 'ui',
            safe_mode: false,
            pending_restart: false,
            pending_restart_fields: [],
            etag: '"rev-1"',
            config: {},
            provenance: {},
          };
        }
        return {};
      },
      {
        mode: 'tauri',
        getActiveProfile: async () => ({
          id: 'remote_station',
          name: 'Home Station',
          mode: 'remote',
          base_url: 'https://station.example.com',
          device_role: 'companion',
        }),
        getAstralPermissionStatus: async () => ({
          os: 'linux_wayland',
          accessibility_granted: true,
          screen_recording_granted: true,
          input_monitoring_granted: false,
          screen_unlocked: true,
          overlay_exclusion_supported: false,
          physical_mouse_hook_supported: false,
          remediation_steps: [],
        }),
        listAstralRunningApps: async () => [],
      },
    );

    const { unmount } = render(
      <SettingsHub
        client={new AuraWorkspaceClient(remoteBridge)}
        initialSection="aura_astral"
        deviceId="dev_comp_1"
      />,
    );

    await waitFor(() => expect(screen.getByTestId('astral-companion-notice')).toBeInTheDocument());
    expect(screen.getByTestId('astral-companion-notice')).toHaveTextContent(
      /Live screen control on remote servers arrives in a future update/i,
    );
    expect(screen.getByRole('button', { name: 'Enable Aura Astral' })).toBeDisabled();
    unmount();

    const webBridge = new MockRuntimeBridge(
      (path) => {
        if (path === '/v1/app/config') {
          return {
            active_revision: 1,
            global_revision: 1,
            node_local_revision: 0,
            config_mode: 'ui',
            safe_mode: false,
            pending_restart: false,
            pending_restart_fields: [],
            etag: '"rev-1"',
            config: {},
            provenance: {},
          };
        }
        return {};
      },
      { mode: 'web' },
    );

    render(
      <SettingsHub
        client={new AuraWorkspaceClient(webBridge)}
        initialSection="aura_astral"
        deviceId="dev_web_1"
      />,
    );

    await waitFor(() => expect(screen.getByTestId('astral-desktop-app-notice')).toBeInTheDocument());
    expect(screen.queryByTestId('astral-companion-notice')).not.toBeInTheDocument();
  });

  it('displays the auto-detected Live AI Profile, remediation guidance, and default live mode selector', async () => {
    const applyBodies: Array<Record<string, unknown>> = [];
    const bridge = new MockRuntimeBridge(
      (path, method, body) => {
        if (path === '/v1/app/config' && method === 'GET') {
          return {
            active_revision: 4,
            global_revision: 4,
            node_local_revision: 0,
            config_mode: 'ui',
            safe_mode: false,
            pending_restart: false,
            pending_restart_fields: [],
            etag: '"rev-4"',
            config: {
              desktop: {
                enabled: false,
                live_node: { enabled: false },
                astral: { default_live_mode: 'guide' },
              },
              talk: { realtime: { vision_enabled: false } },
            },
            provenance: {},
          };
        }
        if (path === '/v1/app/desktop/astral/profile' && method === 'GET') {
          return {
            transport: 'gemini_live',
            voice_mode: 'full_duplex',
            vision_mode: 'native_live',
            display_label: 'Gemini Live (Live Voice & Vision)',
            zero_gpu_ready: true,
          };
        }
        if (path === '/v1/app/desktop/sessions/dsess_1/mode' && method === 'POST') {
          return {
            session_id: 'dsess_1',
            mode: 'guide',
            state: 'active',
          };
        }
        if (path === '/v1/app/config/validate' && method === 'POST') {
          return {
            valid: true,
            tier_required: 2,
            biometric_required: true,
            biometric_reasons: ['desktop.live_node.enabled'],
            restart_required: true,
            restart_fields: ['desktop.enabled', 'desktop.live_node.enabled'],
            canonical_patch_sha256: 'c'.repeat(64),
            diff: [],
          };
        }
        if (path === '/v1/app/config/challenge' && method === 'POST') {
          return {
            nonce: 'f'.repeat(32),
            domain: 'aura-config-apply-v1',
            device_id: 'dev_local_2',
            action_kind: 'config_apply',
            base_revision: 4,
            payload_sha256: 'c'.repeat(64),
            expires_at: '2026-12-24T12:00:00Z',
          };
        }
        if (path === '/v1/app/config/apply' && method === 'POST') {
          applyBodies.push((body || {}) as Record<string, unknown>);
          return {
            revision: 5,
            active_revision: 5,
            global_revision: 5,
            node_local_revision: 0,
            tier_applied: 2,
            restart_required: true,
            pending_restart: true,
            pending_restart_fields: ['desktop.enabled'],
            biometric_verified: true,
            restarting: true,
          };
        }
        return {};
      },
      {
        mode: 'tauri',
        getActiveProfile: async () => ({
          id: 'local_2',
          name: 'This Computer',
          mode: 'local',
          base_url: 'http://127.0.0.1:8285',
          device_role: 'companion',
        }),
        getAstralPermissionStatus: async () => ({
          os: 'macos',
          accessibility_granted: true,
          screen_recording_granted: true,
          input_monitoring_granted: true,
          screen_unlocked: true,
          overlay_exclusion_supported: true,
          physical_mouse_hook_supported: true,
          remediation_steps: [],
        }),
        listAstralRunningApps: async () => [{ app_id: 'com.apple.Safari', display_name: 'Safari' }],
      },
    );

    const { unmount } = render(
      <SettingsHub
        client={new AuraWorkspaceClient(bridge)}
        initialSection="aura_astral"
        deviceId="dev_local_2"
      />,
    );

    await waitFor(() => expect(screen.getByTestId('astral-ai-profile-card')).toBeInTheDocument());
    expect(screen.getByTestId('astral-ai-profile-label')).toHaveTextContent(
      'Gemini Live (Live Voice & Vision)',
    );
    expect(screen.getByText('Live Voice Ready')).toBeInTheDocument();
    expect(screen.getByText('Live Vision')).toBeInTheDocument();
    expect(screen.getByText('No GPU required')).toBeInTheDocument();
    expect(screen.queryByTestId('astral-ai-profile-remediation')).not.toBeInTheDocument();

    const wsClient = new AuraWorkspaceClient(bridge);
    const modeRes = await wsClient.transitionDesktopSessionMode('dsess_1', 'guide');
    expect(modeRes).toEqual({ session_id: 'dsess_1', mode: 'guide', state: 'active' });

    await waitFor(() => expect(screen.getByRole('button', { name: 'Safari' })).toBeInTheDocument());
    fireEvent.click(screen.getByRole('button', { name: 'Co-Pilot (Interactive)' }));
    fireEvent.click(screen.getByRole('button', { name: 'Safari' }));
    fireEvent.click(screen.getByRole('button', { name: 'Enable Aura Astral' }));
    await waitFor(() => expect(screen.getByTestId('trusted-passkey-modal')).toBeInTheDocument());
    fireEvent.click(screen.getByRole('button', { name: 'Save & Restart' }));

    await waitFor(() => expect(applyBodies).toHaveLength(1));
    expect(applyBodies[0].patch).toEqual({
      desktop: {
        enabled: true,
        live_node: { enabled: true },
        astral: { default_live_mode: 'copilot' },
      },
      talk: { realtime: { vision_enabled: true } },
    });
    unmount();

    const unavailableBridge = new MockRuntimeBridge(
      (path, method) => {
        if (path === '/v1/app/config' && method === 'GET') {
          return {
            active_revision: 1,
            global_revision: 1,
            node_local_revision: 0,
            config_mode: 'ui',
            safe_mode: false,
            pending_restart: false,
            pending_restart_fields: [],
            etag: '"rev-1"',
            config: {},
            provenance: {},
          };
        }
        if (path === '/v1/app/desktop/astral/profile' && method === 'GET') {
          return {
            transport: 'unavailable',
            voice_mode: 'text_only',
            vision_mode: 'disabled',
            display_label: 'No AI model configured',
            zero_gpu_ready: true,
            remediation:
              'Add a Gemini, OpenAI, Anthropic, or OpenRouter API key in Settings → Models & Budget to enable Aura Astral.',
          };
        }
        return {};
      },
      { mode: 'web' },
    );

    render(
      <SettingsHub
        client={new AuraWorkspaceClient(unavailableBridge)}
        initialSection="aura_astral"
        deviceId="dev_web_2"
      />,
    );

    await waitFor(() => expect(screen.getByTestId('astral-ai-profile-remediation')).toBeInTheDocument());
    expect(screen.getByText('Setup needed')).toBeInTheDocument();
    expect(screen.queryByText('No GPU required')).not.toBeInTheDocument();
    expect(screen.queryByText('Text Guidance')).not.toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Open Models & Budget' })).toBeInTheDocument();
    expect(screen.getByTestId('astral-ai-profile-remediation')).toHaveTextContent(
      /Models & Budget/i,
    );
  });

  it('supports 3 visual grounding presets, /v1/models discovery, Vault Secret Picker, 1-click Cloud Live fallback, and Save & Restart', async () => {
    const applyBodies: Array<Record<string, unknown>> = [];
    const probeBodies: Array<Record<string, unknown>> = [];
    let failProbe = false;

    const bridge = new MockRuntimeBridge(
      (path, method, body) => {
        if (path === '/v1/app/config' && method === 'GET') {
          return {
            active_revision: 7,
            global_revision: 7,
            node_local_revision: 0,
            config_mode: 'ui',
            safe_mode: false,
            pending_restart: false,
            pending_restart_fields: [],
            etag: '"rev-7"',
            config: {
              desktop: {
                enabled: true,
                live_node: { enabled: true },
                astral: { default_live_mode: 'guide' },
                grounding: { preset: 'cloud_live' },
              },
              talk: { realtime: { vision_enabled: true } },
            },
            provenance: {},
          };
        }
        if (path === '/v1/app/secrets' && method === 'GET') {
          return {
            secrets: [{ name: 'homelab_vllm_key', updated_at: '2026-12-24T00:00:00Z' }],
          };
        }
        if (path === '/v1/app/desktop/astral/grounder/probe' && method === 'POST') {
          probeBodies.push((body || {}) as Record<string, unknown>);
          if (failProbe) {
            throw new Error('Local vision server is unreachable. Start Ollama or switch to Cloud Live.');
          }
          return {
            reachable: true,
            latency_ms: 28,
            discovered_models: [
              { id: 'qwen3-vl:8b', label: 'qwen3-vl:8b', vision_capable: true },
              { id: 'llama3.2:3b', label: 'llama3.2:3b', vision_capable: false },
            ],
            egress_zone: 'local',
          };
        }
        if (path === '/v1/app/config/validate' && method === 'POST') {
          return {
            valid: true,
            tier_required: 2,
            biometric_required: true,
            biometric_reasons: ['desktop.grounding.preset'],
            restart_required: true,
            restart_fields: ['desktop.grounding.preset'],
            canonical_patch_sha256: 'a'.repeat(64),
            diff: [],
          };
        }
        if (path === '/v1/app/config/challenge' && method === 'POST') {
          return {
            nonce: 'b'.repeat(32),
            domain: 'aura-config-apply-v1',
            device_id: 'dev_ground_1',
            action_kind: 'config_apply',
            base_revision: 7,
            payload_sha256: 'a'.repeat(64),
            expires_at: '2026-12-24T12:00:00Z',
          };
        }
        if (path === '/v1/app/config/apply' && method === 'POST') {
          applyBodies.push((body || {}) as Record<string, unknown>);
          return {
            revision: 8,
            active_revision: 8,
            global_revision: 8,
            node_local_revision: 0,
            tier_applied: 2,
            restart_required: true,
            pending_restart: true,
            pending_restart_fields: ['desktop.grounding.preset'],
            biometric_verified: true,
            restarting: true,
          };
        }
        return {};
      },
      {
        mode: 'tauri',
        getActiveProfile: async () => ({
          id: 'local_g1',
          name: 'This Computer',
          mode: 'local',
          base_url: 'http://127.0.0.1:8285',
          device_role: 'companion',
        }),
        getAstralPermissionStatus: async () => ({
          os: 'macos',
          accessibility_granted: true,
          screen_recording_granted: true,
          input_monitoring_granted: true,
          screen_unlocked: true,
          overlay_exclusion_supported: true,
          physical_mouse_hook_supported: true,
          remediation_steps: [],
        }),
        listAstralRunningApps: async () => [{ app_id: 'com.figma.Desktop', display_name: 'Figma' }],
      },
    );

    render(
      <SettingsHub
        client={new AuraWorkspaceClient(bridge)}
        initialSection="aura_astral"
        deviceId="dev_ground_1"
      />,
    );

    await waitFor(() => expect(screen.getByTestId('astral-grounding-card')).toBeInTheDocument());
    expect(screen.getByTestId('astral-grounding-preset-cloud_live')).toHaveAttribute('aria-pressed', 'true');
    expect(screen.getByTestId('astral-grounding-preset-hybrid_turbo')).toBeInTheDocument();
    expect(screen.getByTestId('astral-grounding-preset-local_only')).toBeInTheDocument();
    expect(screen.queryByTestId('astral-local-grounder-form')).not.toBeInTheDocument();

    fireEvent.click(screen.getByTestId('astral-grounding-preset-hybrid_turbo'));
    await waitFor(() => expect(screen.getByTestId('astral-local-grounder-form')).toBeInTheDocument());

    const keySelect = screen.getByLabelText(/Server API Key/i);
    await waitFor(() => expect(screen.getByRole('option', { name: 'homelab_vllm_key' })).toBeInTheDocument());
    fireEvent.change(keySelect, { target: { value: 'vault://homelab_vllm_key' } });

    fireEvent.click(screen.getByRole('button', { name: 'Test & Discover Models' }));
    await waitFor(() => expect(screen.getByTestId('astral-grounder-probe-ok')).toBeInTheDocument());
    expect(probeBodies[0]).toEqual({
      endpoint_url: 'http://127.0.0.1:11434/v1',
      allow_lan_local_http: false,
      api_key_ref: 'vault://homelab_vllm_key',
    });
    expect(screen.getByTestId('astral-grounder-model-picker')).toBeInTheDocument();
    expect(screen.getByRole('option', { name: /qwen3-vl:8b \(Vision recommended\)/i })).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Save Grounding Settings' }));
    await waitFor(() => expect(screen.getByTestId('trusted-passkey-modal')).toBeInTheDocument());
    fireEvent.click(screen.getByRole('button', { name: 'Save & Restart' }));
    await waitFor(() => expect(applyBodies).toHaveLength(1));
    expect(applyBodies[0].patch).toEqual({
      desktop: {
        grounding: {
          preset: 'hybrid_turbo',
          local_endpoint_url: 'http://127.0.0.1:11434/v1',
          local_model: 'qwen3-vl:8b',
          allow_lan_local_http: false,
          local_api_key_ref: 'vault://homelab_vllm_key',
        },
      },
    });

    // The request has only arrived. Until the screen has finished saving, the
    // passkey dialog is still open and the form is about to reload its values.
    await screen.findByText('Visual grounding settings saved.');
    expect(screen.queryByTestId('trusted-passkey-modal')).not.toBeInTheDocument();
    // Aura is restarting and the config is not read again yet: the form keeps
    // showing what was just saved instead of the value from before.
    await act(async () => {});
    expect(screen.getByTestId('astral-grounding-preset-hybrid_turbo')).toHaveAttribute('aria-pressed', 'true');

    failProbe = true;
    fireEvent.click(screen.getByTestId('astral-grounding-preset-local_only'));
    fireEvent.click(screen.getByRole('button', { name: 'Test & Discover Models' }));
    await waitFor(() => expect(screen.getByTestId('astral-grounder-probe-error')).toBeInTheDocument());
    fireEvent.click(screen.getByRole('button', { name: 'Switch to Cloud Live' }));
    expect(screen.getByTestId('astral-grounding-preset-cloud_live')).toHaveAttribute('aria-pressed', 'true');

    // Cloud Live is what this screen last read, so going there drops the edits.
    fireEvent.click(screen.getByTestId('astral-grounding-preset-hybrid_turbo'));
    expect(screen.getByLabelText(/Server API Key/i)).toHaveValue('');
    // So does clicking that preset's own card.
    fireEvent.change(screen.getByLabelText(/Server API Key/i), { target: { value: 'vault://homelab_vllm_key' } });
    fireEvent.click(screen.getByTestId('astral-grounding-preset-cloud_live'));
    fireEvent.click(screen.getByTestId('astral-grounding-preset-hybrid_turbo'));
    expect(screen.getByLabelText(/Server API Key/i)).toHaveValue('');
  });

  it('routes aura://astral-focus-approval from overlay to Inbox and highlights the target approval card in main App', async () => {
    const bridge = new MockRuntimeBridge(
      (path) => {
        if (path === '/v1/app/auth/session') {
          return {
            authenticated: true,
            device_id: 'dev_local_1',
            owner_id: 'local-owner',
            csrf_token: 'csrf_1',
          };
        }
        if (path === '/v1/app/personas') {
          return { default_agent_id: 'main', personas: [{ id: 'main', name: 'Aura', default: true }] };
        }
        if (path === '/v1/app/sessions?limit=50') {
          return { sessions: [], has_more: false };
        }
        if (path === '/v1/app/approvals') {
          return {
            approvals: [
              {
                token_id: 'tok_other',
                approval_id: 'apr_other',
                tool_name: 'shell.exec',
                risk_class: 'high',
                arguments_digest: 'a'.repeat(64),
                card_text: 'Run another command',
                state: 'pending',
              },
              {
                token_id: 'tok_astral_99',
                approval_id: 'apr_astral_99',
                tool_name: 'desktop.commit',
                risk_class: 'high',
                arguments_digest: 'b'.repeat(64),
                card_text: 'Click Send Email in Mail',
                state: 'pending',
              },
            ],
          };
        }
        if (path === '/v1/app/clarifications') return { clarifications: [] };
        if (path === '/v1/app/commands') return { commands: [], groups: [] };
        if (path === '/v1/app/canvas/panels') return { panels: [] };
        if (path === '/v1/app/nodes') return { targets: [] };
        if (path === '/v1/app/projects?include_archived=false') {
          return { projects: [], general_session_count: 0 };
        }
        return {};
      },
      { mode: 'tauri' },
    );

    render(<App initialClient={new AuraWorkspaceClient(bridge)} />);

    await waitFor(
      () => {
        expect(screen.getByTestId('approval-card-tok_other')).toBeInTheDocument();
        expect(bridge.hasAstralFocusListener()).toBe(true);
      },
      { timeout: 4000 },
    );

    act(() => {
      bridge.emitAstralFocusApproval({
        session_id: 'sess_copilot_2',
        action: 'focus_approval',
        approval_id: 'apr_astral_99',
      });
    });

    await waitFor(() => expect(window.location.pathname).toBe('/inbox'), { timeout: 4000 });
    await waitFor(() => expect(screen.getByTestId('approval-card-tok_astral_99')).toBeInTheDocument(), { timeout: 4000 });
  });

  it('keeps overlay.html entry completely isolated from workspace SPA, auth, and API client', async () => {
    const fsSpec = 'node:' + 'fs';
    const pathSpec = 'node:' + 'path';
    const fsMod = (await import(/* @vite-ignore */ fsSpec)) as {
      readFileSync: (p: string, enc: 'utf8') => string;
    };
    const pathMod = (await import(/* @vite-ignore */ pathSpec)) as {
      resolve: (...parts: string[]) => string;
    };

    const overlayHtml = fsMod.readFileSync(pathMod.resolve('overlay.html'), 'utf8');
    const overlayMain = fsMod.readFileSync(pathMod.resolve('src/overlay-main.tsx'), 'utf8');
    const overlayHud = fsMod.readFileSync(
      pathMod.resolve('src/features/astral/AstralOverlayHud.tsx'),
      'utf8',
    );

    expect(overlayHtml).toContain('/src/overlay-main.tsx');
    expect(overlayHtml).not.toContain('/src/main.tsx');

    for (const src of [overlayMain, overlayHud]) {
      expect(src).not.toMatch(/api\/client/);
      expect(src).not.toMatch(/platform\/bridge/);
      expect(src).not.toMatch(/\bApp\b/);
      expect(src).not.toContain('api_request');
      expect(src).not.toContain('keychain_pair_remote');
    }
  });
});
