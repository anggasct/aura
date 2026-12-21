import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { AuraWorkspaceClient } from '../api/client';
import type { ClientErrorGroupView, ConfigDocumentResponse, WebMeResponse } from '../api/types';
import { ErrorBoundary } from '../components/ErrorBoundary';
import { OperationsHubScreen } from '../features/ops/OperationsHubScreen';
import { ChannelsScreen } from '../features/settings/ChannelsScreen';
import { SettingsHub } from '../features/settings/SettingsHub';
import {
  addTelemetryBreadcrumb,
  attachTelemetryClient,
  flushPendingDesktopCrash,
  getTelemetryBreadcrumbs,
  reportClientError,
  resetTelemetryStateForTests,
  scrubTelemetryText,
} from '../platform/telemetry';
import { MockRuntimeBridge } from './mockBridge';

const OWNER_ME: WebMeResponse = {
  device_id: 'dev_owner_99',
  owner_id: 'owner_1',
  device_name: 'Operator Browser',
  platform: 'web',
  capabilities: ['chat', 'approvals', 'config_admin'],
};

function makeControlPlaneDoc(): ConfigDocumentResponse {
  return {
    active_revision: 7,
    global_revision: 6,
    node_local_revision: 1,
    config_mode: 'ui',
    safe_mode: false,
    pending_restart: false,
    pending_restart_fields: [],
    etag: '"rev-7"',
    config: {
      models: {
        providers: {
          openrouter: {
            protocol: 'openai_chat_compat',
            base_url: 'https://openrouter.ai/api/v1',
            api_key_ref: 'vault://openrouter_api_key',
          },
        },
        definitions: {
          openrouter_claude_sonnet: {
            provider: 'openrouter',
            model: 'anthropic/claude-sonnet-4-5',
          },
        },
        routing: {
          agent: 'default',
        },
        adaptive: {
          enabled: false,
        },
      },
      model_routes: {
        default: { candidates: ['openrouter_claude_sonnet'] },
        primary: { candidates: ['openrouter_claude_sonnet'] },
        auxiliary: { candidates: ['openrouter_claude_sonnet'] },
      },
      usage: {
        daily_budget_micros: 12_000_000,
        monthly_budget_micros: 120_000_000,
      },
      broadcast: {
        destinations: {
          ops_alerts: { channel: 'telegram', target: '12345' },
        },
      },
      self_improvement: {
        enabled: false,
        cycle_interval: '24h',
        curation_interval: '168h',
        pass_interval: '5m',
        approval_ttl: '72h',
        log_retention: '720h',
        max_proposals_per_cycle: 2,
        per_proposal_budget_micros: 500_000,
        stale_skill_days: 30,
        stale_routine_days: 30,
        reject_cooldown_occurrences: 3,
        proposer_model_route: 'default',
        reviewer_model_route: 'default',
        destination_alias: 'ops_alerts',
        benchmark_gate_enabled: true,
        zones: {
          skills: 'propose_only',
          routines: 'propose_only',
          instructions: 'propose_only',
          curation: 'propose_only',
          configuration: 'off',
        },
      },
      channels: {
        discord: { enabled: false, accounts: [] },
        telegram: { enabled: false, accounts: [] },
        slack: { enabled: false, mode: 'socket' },
        matrix: { enabled: false },
        email: { enabled: false, accounts: [] },
      },
    },
    provenance: {},
  };
}

function ThrowOnRender({ shouldThrow }: { shouldThrow: boolean }) {
  if (shouldThrow) {
    throw new Error('Crash with Bearer superSecretToken123456789 at /home/alice/repo/App.tsx');
  }
  return <div>Healthy Workspace</div>;
}

describe('Zero-Friction Models, Guided Vault Migration, Client Telemetry & Zero-YAML Parity', () => {
  beforeEach(() => {
    resetTelemetryStateForTests();
  });

  it('auto-discovers enriched models with capability/pricing pills and wires 1-tap Primary, Fallback, and Fast roles atomically', async () => {
    const bridge = new MockRuntimeBridge((path, method) => {
      if (path === '/v1/app/config') return makeControlPlaneDoc();
      if (path === '/v1/app/secrets') {
        return {
          secrets: [
            {
              name: 'openrouter_api_key',
              configured: true,
              fingerprint: 'sha256:or123456',
              key_version: 1,
              mesh_scope: 'global',
              updated_at: '2026-12-20T00:00:00Z',
              updated_by: 'owner',
            },
          ],
        };
      }
      if (path === '/v1/app/secrets/legacy') return { count: 0, items: [] };
      if (path === '/v1/app/config/test-connection' && method === 'POST') {
        return {
          ok: true,
          status: 200,
          latency_ms: 38,
          discovery_supported: true,
          discovered_models: [
            {
              id: 'anthropic/claude-sonnet-4-5',
              display_name: 'Claude Sonnet 4.5',
              context_tokens: 200000,
              capabilities: {
                streaming: true,
                tools: true,
                structured_output: true,
                vision: true,
                reasoning: true,
                tokenizer: 'cl100k_base',
                egress_zone: 'cloud',
              },
              pricing: { micros_per_input_token: 3, micros_per_output_token: 15 },
            },
            {
              id: 'google/gemini-2.5-flash',
              display_name: 'Gemini 2.5 Flash',
              context_tokens: 1000000,
              capabilities: {
                streaming: true,
                tools: true,
                structured_output: true,
                vision: true,
                reasoning: false,
                tokenizer: 'o200k_base',
                egress_zone: 'cloud',
              },
              pricing: { micros_per_input_token: 0.15, micros_per_output_token: 0.6 },
            },
          ],
        };
      }
      if (path === '/v1/app/config/validate' && method === 'POST') {
        return {
          valid: true,
          tier_required: 1,
          biometric_required: false,
          restart_required: false,
          canonical_patch_sha256: 'c'.repeat(64),
          diff: [],
        };
      }
      if (path === '/v1/app/config/apply' && method === 'POST') {
        return {
          revision: 8,
          active_revision: 8,
          global_revision: 7,
          node_local_revision: 1,
          tier_applied: 1,
          restart_required: false,
          pending_restart: false,
          pending_restart_fields: [],
          biometric_verified: false,
          reloaded_subsystems: ['models'],
        };
      }
      return {};
    });

    const client = new AuraWorkspaceClient(bridge);
    render(<SettingsHub client={client} initialSection="models" />);

    await waitFor(() => expect(screen.getByTestId('provider-card-openrouter')).toBeInTheDocument());
    expect(screen.queryByTestId('custom-model-fallback-openrouter')).not.toBeInTheDocument();

    fireEvent.click(screen.getByTestId('connect-discover-openrouter'));

    await waitFor(() => expect(screen.getByTestId('provider-model-row-google/gemini-2.5-flash')).toBeInTheDocument());
    expect(screen.getByText('1M ctx')).toBeInTheDocument();
    expect(screen.getByText('$3.00/$15.00 / 1M')).toBeInTheDocument();
    expect(screen.getAllByText('Vision').length).toBeGreaterThanOrEqual(1);
    expect(screen.getAllByText('Reasoning').length).toBeGreaterThanOrEqual(1);

    fireEvent.click(screen.getByTestId('role-fast-google/gemini-2.5-flash'));

    await waitFor(() => expect(bridge.calls.some((c) => c.path === '/v1/app/config/apply')).toBe(true));
    const applyCall = bridge.calls.find((c) => c.path === '/v1/app/config/apply');
    expect(applyCall?.body).toMatchObject({
      patch: {
        models: {
          definitions: {
            openrouter_google_gemini_2_5_flash: expect.objectContaining({
              provider: 'openrouter',
              model: 'google/gemini-2.5-flash',
            }),
          },
          routing: expect.objectContaining({
            summarize: 'auxiliary',
            title: 'auxiliary',
            curation: 'auxiliary',
            compression: 'auxiliary',
            profiling: 'auxiliary',
          }),
          adaptive: expect.objectContaining({
            enabled: true,
            fast_route: 'openrouter_google_gemini_2_5_flash',
          }),
        },
        model_routes: {
          auxiliary: {
            candidates: ['openrouter_google_gemini_2_5_flash', 'openrouter_claude_sonnet'],
          },
        },
      },
    });
  });

  it('guides legacy file:// secret migration through the 3-step Passkey modal with connectivity verification and shred guidance', async () => {
    let migratedDone = false;
    const bridge = new MockRuntimeBridge((path, method) => {
      if (path === '/v1/app/config') return makeControlPlaneDoc();
      if (path === '/v1/app/secrets') return { secrets: [] };
      if (path === '/v1/app/secrets/legacy') {
        if (migratedDone) return { count: 0, items: [] };
        return {
          count: 1,
          items: [
            {
              source_id: 'leg_abcdef0123456789',
              display_path: '.../secrets/router9-api-key',
              basename: 'router9-api-key',
              config_paths: ['models.providers.router9.api_key_ref'],
              suggested_vault_name: 'router9_api_key',
              already_in_vault: false,
              status: 'ready',
              file_fingerprint: 'sha256:99aa88bb',
              content_sha256: '9'.repeat(64),
              source_layer: 'yaml',
              locked: false,
              test_kind: 'model',
              test_provider: 'router9',
            },
          ],
        };
      }
      if (path === '/v1/app/config/challenge' && method === 'POST') {
        return {
          nonce: 'nonce_mig_1',
          domain: 'aura-config-apply-v1',
          device_id: 'dev_owner_99',
          action_kind: 'secret_write',
          base_revision: 7,
          payload_sha256: 'd'.repeat(64),
          expires_at: '2027-01-01T00:00:00Z',
        };
      }
      if (path === '/v1/app/secrets/migrate' && method === 'POST') {
        migratedDone = true;
        return {
          revision: 8,
          active_revision: 8,
          global_revision: 7,
          node_local_revision: 1,
          reloaded_subsystems: ['models'],
          migrated: [
            {
              source_id: 'leg_abcdef0123456789',
              target_vault_name: 'router9_api_key',
              fingerprint: 'sha256:99aa88bb',
              mesh_scope: 'global',
              config_paths: ['models.providers.router9.api_key_ref'],
              connectivity: { tested: true, ok: true, status: 200, latency_ms: 41 },
              shred_guidance: {
                display_path: '.../secrets/router9-api-key',
                linux_cmd: 'shred -u /path/to/router9-api-key',
                macos_cmd: 'rm -P /path/to/router9-api-key',
                cli_cmd: 'aura secrets shred-legacy --apply',
                yaml_cleanup_required: true,
              },
            },
          ],
        };
      }
      return {};
    });

    const client = new AuraWorkspaceClient(bridge);
    render(<SettingsHub client={client} initialSection="secrets" />);

    await waitFor(() => expect(screen.getByTestId('legacy-secrets-banner')).toBeInTheDocument());
    fireEvent.click(screen.getByTestId('open-legacy-migration-button'));
    expect(screen.getByTestId('migration-step-1')).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: /Continue to Passkey Sign/i }));
    expect(screen.getByTestId('migration-step-2')).toBeInTheDocument();

    fireEvent.click(screen.getByTestId('confirm-legacy-migration-button'));

    await waitFor(() => expect(screen.getByTestId('migration-step-3')).toBeInTheDocument());
    expect(screen.getByText(/Verified · HTTP 200 · 41ms/i)).toBeInTheDocument();
    expect(screen.getByTestId('shred-guidance-router9_api_key')).toHaveTextContent('aura secrets shred-legacy --apply');

    const challengeCall = bridge.calls.find((c) => c.path === '/v1/app/config/challenge');
    expect(challengeCall?.body).toMatchObject({ action_kind: 'secret_write', base_revision: 7 });

    const migrateCall = bridge.calls.find((c) => c.path === '/v1/app/secrets/migrate');
    expect(migrateCall?.body).toMatchObject({
      base_revision: 7,
      verify_connectivity: true,
      items: [
        {
          source_id: 'leg_abcdef0123456789',
          target_vault_name: 'router9_api_key',
          mesh_scope: 'global',
          expected_content_sha256: '9'.repeat(64),
        },
      ],
      unlock_proof: expect.objectContaining({ nonce: 'nonce_mig_1' }),
    });
  });

  it('scrubs secrets/PII in telemetry.ts, catches render crashes in ErrorBoundary, and flushes pending Tauri desktop Rust panics', async () => {
    const scrubbed = scrubTelemetryText(
      'Authorization: Bearer secretTok1234567890 sk-prodKey12345678901234 user@example.com /home/alice/app?token=abc123',
    );
    expect(scrubbed).not.toContain('secretTok1234567890');
    expect(scrubbed).not.toContain('sk-prodKey12345678901234');
    expect(scrubbed).not.toContain('user@example.com');
    expect(scrubbed).not.toContain('alice');
    expect(scrubbed).not.toContain('abc123');

    for (let i = 0; i < 20; i++) {
      addTelemetryBreadcrumb('ui', `click-${i}`);
    }
    expect(getTelemetryBreadcrumbs().length).toBe(15);

    const bridge = new MockRuntimeBridge((path, method) => {
      if (path === '/v1/app/diagnostics/client-errors' && method === 'POST') {
        return { accepted: 1, deduplicated: 0, group_ids: ['grp_1'] };
      }
      return {};
    });
    const client = new AuraWorkspaceClient(bridge);
    attachTelemetryClient(client);

    const first = await reportClientError(
      { kind: 'api_error', severity: 'error', title: 'HTTP 502', message: 'upstream error' },
      { nowMs: 1000 },
    );
    const dup = await reportClientError(
      { kind: 'api_error', severity: 'error', title: 'HTTP 502', message: 'upstream error' },
      { nowMs: 5000 },
    );
    expect(first).toBe(true);
    expect(dup).toBe(false);

    const errSpy = vi.spyOn(console, 'error').mockImplementation(() => undefined);
    try {
      render(
        <ErrorBoundary>
          <ThrowOnRender shouldThrow />
        </ErrorBoundary>,
      );
      expect(screen.getByTestId('error-boundary-fallback')).toBeInTheDocument();
      expect(screen.getByTestId('error-boundary-fallback').textContent).not.toContain('superSecretToken123456789');
      expect(screen.getByTestId('error-boundary-fallback').textContent).not.toContain('alice');
    } finally {
      errSpy.mockRestore();
    }

    await waitFor(() =>
      expect(
        bridge.calls.some(
          (c) =>
            c.path === '/v1/app/diagnostics/client-errors' &&
            JSON.stringify(c.body).includes('"kind":"render_crash"'),
        ),
      ).toBe(true),
    );

    const invokeMock = vi.fn(async () => ({
      client_platform: 'desktop',
      kind: 'rust_panic',
      severity: 'fatal',
      title: 'Rust panic: index out of bounds',
      message: 'panic at /Users/bob/src/lib.rs',
      component: 'src/lib.rs:42:1',
      app_version: '0.1.0',
      os_version: 'macos-aarch64',
      stack_trace: 'frame 0: aura_desktop_lib::run',
    }));
    (window as unknown as { __TAURI_INTERNALS__?: { invoke: typeof invokeMock } }).__TAURI_INTERNALS__ = {
      invoke: invokeMock,
    };
    try {
      const flushed = await flushPendingDesktopCrash(client);
      expect(flushed).toBe(true);
      expect(invokeMock).toHaveBeenNthCalledWith(1, 'diagnostics_peek_pending_crash');
      expect(invokeMock).toHaveBeenNthCalledWith(2, 'diagnostics_clear_pending_crash');
      const rustCall = bridge.calls
        .filter((c) => c.path === '/v1/app/diagnostics/client-errors')
        .pop();
      expect(JSON.stringify(rustCall?.body)).toContain('"kind":"rust_panic"');
      expect(JSON.stringify(rustCall?.body)).not.toContain('bob');
    } finally {
      delete (window as unknown as { __TAURI_INTERNALS__?: unknown }).__TAURI_INTERNALS__;
    }
  });

  it('operates OperationsHubScreen Health & Diagnostics tab (Station health, inspect drawer, resolve, promote, delete, live WS refresh)', async () => {
    let groups: ClientErrorGroupView[] = [
      {
        id: 'grp_web_1',
        fingerprint: 'f'.repeat(64),
        client_platform: 'web',
        kind: 'render_crash',
        severity: 'fatal',
        status: 'open',
        title: 'TypeError: Cannot read properties of undefined',
        component: 'ModelsScreen',
        route_or_screen: '/settings/models',
        sample_message: 'Cannot read properties of undefined',
        sample_stack: 'at ModelsScreen (ModelsScreen.tsx:44)',
        occurrence_count: 3,
        affected_devices: 2,
        first_seen_at: '2026-12-20T07:00:00Z',
        last_seen_at: '2026-12-20T08:00:00Z',
        updated_at: '2026-12-20T08:00:00Z',
        limitation_entry_id: '',
      },
    ];

    const bridge = new MockRuntimeBridge((path, method, body) => {
      if (path.startsWith('/v1/app/diagnostics/client-errors/grp_web_1/promote-limitation') && method === 'POST') {
        groups = groups.map((g) => (g.id === 'grp_web_1' ? { ...g, limitation_entry_id: 'lim_42' } : g));
        return { group: groups[0], limitation_entry_id: 'lim_42' };
      }
      if (path === '/v1/app/diagnostics/client-errors/grp_web_1' && method === 'GET') {
        return {
          group: groups[0],
          events: [
            {
              id: 'ev_1',
              group_id: 'grp_web_1',
              device_id: 'dev_owner_99',
              client_platform: 'web',
              kind: 'render_crash',
              severity: 'fatal',
              message: 'Cannot read properties of undefined',
              breadcrumbs: [{ ts: '2026-12-20T07:59:59Z', category: 'navigation', message: '/settings/models' }],
              created_at: '2026-12-20T08:00:00Z',
            },
          ],
        };
      }
      if (path === '/v1/app/diagnostics/client-errors/grp_web_1' && method === 'PATCH') {
        const nextStatus = (body as { status: 'open' | 'resolved' | 'ignored' }).status;
        groups = groups.map((g) => (g.id === 'grp_web_1' ? { ...g, status: nextStatus } : g));
        return { group: groups[0] };
      }
      if (path === '/v1/app/diagnostics/client-errors/grp_web_1' && method === 'DELETE') {
        groups = [];
        return { deleted: true, id: 'grp_web_1' };
      }
      if (path.startsWith('/v1/app/diagnostics/client-errors') && method === 'GET') {
        return {
          summary: {
            open_groups: groups.filter((g) => g.status === 'open').length,
            fatal_groups_24h: groups.length,
            events_24h: 3,
            sentry_forwarding_enabled: false,
          },
          health_findings: [
            { code: 'client_fatal_errors', status: 'degraded', message: '1 fatal client crash in last 15m' },
          ],
          groups,
        };
      }
      return {};
    });

    const client = new AuraWorkspaceClient(bridge);
    const { rerender } = render(
      <OperationsHubScreen
        client={client}
        me={OWNER_ME}
        initialTab="health"
        approvals={[]}
        clarifications={[]}
        activeSessionId="main/app/s1"
        onResolveApproval={vi.fn(async () => undefined)}
        onAnswerClarification={vi.fn(async () => undefined)}
        onDesktopPanic={vi.fn(async () => undefined)}
      />,
    );

    await waitFor(() => expect(screen.getByTestId('client-error-group-grp_web_1')).toBeInTheDocument());
    expect(screen.getByTestId('station-health-findings')).toHaveTextContent('client_fatal_errors');

    fireEvent.click(screen.getByRole('button', { name: 'Inspect' }));
    await waitFor(() => expect(screen.getByTestId('client-error-detail-drawer')).toBeInTheDocument());
    expect(screen.getByTestId('client-error-detail-drawer')).toHaveTextContent('at ModelsScreen');
    expect(screen.getByTestId('client-error-detail-drawer')).toHaveTextContent('[navigation] /settings/models');

    fireEvent.click(screen.getByRole('button', { name: 'Promote to Limitation' }));
    await waitFor(() => expect(screen.getByText(/Promoted to Limitation Journal \(lim_42\)/i)).toBeInTheDocument());

    fireEvent.click(screen.getByRole('button', { name: 'Resolve' }));
    await waitFor(() => expect(screen.getByText(/Marked error group as resolved/i)).toBeInTheDocument());

    const listCallsBeforeWs = bridge.calls.filter((c) => c.path.startsWith('/v1/app/diagnostics/client-errors') && c.method === 'GET' && !c.path.includes('grp_web_1')).length;
    rerender(
      <OperationsHubScreen
        client={client}
        me={OWNER_ME}
        initialTab="health"
        approvals={[]}
        clarifications={[]}
        activeSessionId="main/app/s1"
        latestDiagnosticsFrame={{
          stream: 'system',
          type: 'diagnostics.client_error',
          payload: { action: 'reopened', group_id: 'grp_web_1' },
        }}
        onResolveApproval={vi.fn(async () => undefined)}
        onAnswerClarification={vi.fn(async () => undefined)}
        onDesktopPanic={vi.fn(async () => undefined)}
      />,
    );
    await waitFor(() =>
      expect(
        bridge.calls.filter((c) => c.path.startsWith('/v1/app/diagnostics/client-errors') && c.method === 'GET' && !c.path.includes('grp_web_1')).length,
      ).toBeGreaterThan(listCallsBeforeWs),
    );

    fireEvent.click(screen.getByRole('button', { name: 'Delete error group grp_web_1' }));
    await waitFor(() => expect(screen.getByText(/Deleted client error group/i)).toBeInTheDocument());
  });

  it('renders dedicated SelfImprovementScreen with real Go enum auto_if_proven, configuration capped at propose_only, and Passkey confirmation on widening', async () => {
    const bridge = new MockRuntimeBridge((path, method) => {
      if (path === '/v1/app/config') return makeControlPlaneDoc();
      if (path === '/v1/app/secrets') return { secrets: [] };
      if (path === '/v1/app/secrets/legacy') return { count: 0, items: [] };
      if (path === '/v1/app/config/validate' && method === 'POST') {
        return {
          valid: true,
          tier_required: 1,
          biometric_required: true,
          biometric_reasons: ['self_improvement_widened'],
          restart_required: false,
          canonical_patch_sha256: 'e'.repeat(64),
          diff: [{ path: 'self_improvement.enabled', pointer: '/self_improvement/enabled', before: false, after: true, tier: 1, biometric: 'on_lower', reload: 'hot' }],
        };
      }
      if (path === '/v1/app/config/challenge' && method === 'POST') {
        return {
          nonce: 'nonce_si',
          domain: 'aura-config-apply-v1',
          device_id: 'dev_owner_99',
          action_kind: 'config_apply',
          base_revision: 7,
          payload_sha256: 'e'.repeat(64),
          expires_at: '2027-01-01T00:00:00Z',
        };
      }
      if (path === '/v1/app/config/apply' && method === 'POST') {
        return {
          revision: 8,
          active_revision: 8,
          global_revision: 7,
          node_local_revision: 1,
          tier_applied: 1,
          restart_required: false,
          pending_restart: false,
          pending_restart_fields: [],
          biometric_verified: true,
          reloaded_subsystems: ['self_improvement'],
        };
      }
      return {};
    });

    const client = new AuraWorkspaceClient(bridge);
    render(<SettingsHub client={client} initialSection="self_improvement" />);

    await waitFor(() => expect(screen.getByTestId('self-improvement-screen')).toBeInTheDocument());

    const configZone = screen.getByTestId('si-zone-configuration');
    expect(configZone.textContent).not.toContain('Auto If Proven');
    expect(configZone.textContent).not.toContain('Build & Approve');

    fireEvent.click(screen.getByRole('switch', { name: 'Enable Self-Improvement' }));
    const skillsZone = screen.getByTestId('si-zone-skills');
    const autoBtn = Array.from(skillsZone.querySelectorAll('button')).find((b) => b.textContent === 'Auto If Proven');
    expect(autoBtn).toBeTruthy();
    fireEvent.click(autoBtn!);

    fireEvent.change(screen.getByLabelText(/Per-Proposal Budget/i), { target: { value: '1.25' } });
    fireEvent.click(screen.getByRole('button', { name: 'Save Self-Improvement Policy' }));

    await waitFor(() => expect(screen.getByTestId('trusted-passkey-modal')).toBeInTheDocument());
    fireEvent.click(screen.getByRole('button', { name: /Verify & Confirm/i }));

    await waitFor(() => expect(bridge.calls.some((c) => c.path === '/v1/app/config/apply')).toBe(true));
    const applyCall = bridge.calls.find((c) => c.path === '/v1/app/config/apply');
    expect(applyCall?.body).toMatchObject({
      patch: {
        self_improvement: {
          enabled: true,
          per_proposal_budget_micros: 1_250_000,
          zones: {
            skills: 'auto_if_proven',
          },
        },
      },
      unlock_proof: expect.objectContaining({ nonce: 'nonce_si' }),
    });
  });

  it('supports full multi-channel editing (Slack, Matrix, Email IMAP/SMTP) with vault://-only pickers in ChannelsScreen', async () => {
    const onApplyPatch = vi.fn(async () => true);
    render(
      <ChannelsScreen
        doc={makeControlPlaneDoc()}
        secrets={[
          {
            name: 'slack_bot',
            configured: true,
            fingerprint: 'fp_sb',
            key_version: 1,
            mesh_scope: 'global',
            updated_at: '2026-12-20T00:00:00Z',
            updated_by: 'owner',
          },
          {
            name: 'matrix_token',
            configured: true,
            fingerprint: 'fp_mx',
            key_version: 1,
            mesh_scope: 'global',
            updated_at: '2026-12-20T00:00:00Z',
            updated_by: 'owner',
          },
          {
            name: 'mail_pass',
            configured: true,
            fingerprint: 'fp_em',
            key_version: 1,
            mesh_scope: 'global',
            updated_at: '2026-12-20T00:00:00Z',
            updated_by: 'owner',
          },
        ]}
        onApplyPatch={onApplyPatch}
        onTestConnection={vi.fn(async () => ({ ok: true, status: 200, latency_ms: 10 }))}
      />,
    );

    fireEvent.click(screen.getByRole('tab', { name: 'Slack' }));
    fireEvent.click(screen.getByRole('switch', { name: 'Enable Slack' }));
    fireEvent.change(screen.getByLabelText('Team ID'), { target: { value: 'T999999' } });
    fireEvent.change(screen.getByLabelText('Bot Token Ref'), { target: { value: 'vault://slack_bot' } });

    fireEvent.click(screen.getByRole('tab', { name: 'Matrix' }));
    fireEvent.click(screen.getByRole('switch', { name: 'Enable Matrix' }));
    fireEvent.change(screen.getByLabelText('Homeserver URL'), { target: { value: 'https://matrix.example.org' } });
    fireEvent.change(screen.getByLabelText('Access Token Ref'), { target: { value: 'vault://matrix_token' } });

    fireEvent.click(screen.getByRole('tab', { name: /Email/i }));
    fireEvent.click(screen.getByRole('switch', { name: 'Enable Email' }));
    fireEvent.click(screen.getByRole('button', { name: /Add Email Account/i }));
    fireEvent.change(screen.getByLabelText('Email Address'), { target: { value: 'aura@example.com' } });
    fireEvent.change(screen.getByLabelText('IMAP Host'), { target: { value: 'imap.example.com' } });
    fireEvent.change(screen.getByLabelText('IMAP Password Ref'), { target: { value: 'vault://mail_pass' } });
    fireEvent.change(screen.getByLabelText('SMTP Host'), { target: { value: 'smtp.example.com' } });
    fireEvent.change(screen.getByLabelText('SMTP Password Ref'), { target: { value: 'vault://mail_pass' } });

    fireEvent.click(screen.getByRole('button', { name: 'Save Channels' }));
    await waitFor(() => expect(onApplyPatch).toHaveBeenCalledTimes(1));

    const [patch] = onApplyPatch.mock.calls[0] as unknown as [Record<string, unknown>];
    expect(patch).toMatchObject({
      channels: {
        slack: expect.objectContaining({
          enabled: true,
          team_id: 'T999999',
          bot_token_ref: 'vault://slack_bot',
        }),
        matrix: expect.objectContaining({
          enabled: true,
          homeserver: 'https://matrix.example.org',
          access_token_ref: 'vault://matrix_token',
        }),
        email: expect.objectContaining({
          enabled: true,
          accounts: [
            expect.objectContaining({
              address: 'aura@example.com',
              imap: expect.objectContaining({ host: 'imap.example.com', password_ref: 'vault://mail_pass' }),
              smtp: expect.objectContaining({ host: 'smtp.example.com', password_ref: 'vault://mail_pass' }),
            }),
          ],
        }),
      },
    });
  });
});
