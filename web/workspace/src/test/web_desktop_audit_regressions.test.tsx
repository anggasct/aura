import { useState } from 'react';
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { App } from '../App';
import { AuraApiError, AuraWorkspaceClient } from '../api/client';
import type { ConfigDocumentResponse, HubFrame, JsonSchemaNode, ProjectView, SessionListItem } from '../api/types';
import { ErrorBoundary } from '../components/ErrorBoundary';
import { SchemaFormRenderer } from '../components/SchemaFormRenderer';
import { Composer } from '../features/chat/Composer';
import { ModelsScreen } from '../features/settings/ModelsScreen';
import { PersonasScreen } from '../features/settings/PersonasScreen';
import { SecurityScreen } from '../features/settings/SecurityScreen';
import { SettingsHub } from '../features/settings/SettingsHub';
import { TauriRuntimeBridge } from '../platform/bridge';
import {
  flushPendingDesktopCrash,
  installGlobalTelemetry,
  reportClientError,
  resetTelemetryStateForTests,
} from '../platform/telemetry';
import { MockRuntimeBridge } from './mockBridge';

function makeDoc(config: Record<string, unknown>, revision = 3): ConfigDocumentResponse {
  return {
    active_revision: revision,
    global_revision: revision,
    node_local_revision: 0,
    config_mode: 'ui',
    safe_mode: false,
    pending_restart: false,
    pending_restart_fields: [],
    etag: `"rev-${revision}"`,
    config,
    provenance: {},
  };
}

function makeBaseRoutes(overrides?: (path: string, method: string, body: unknown) => unknown) {
  return (path: string, method: string, body: unknown) => {
    if (overrides) {
      const res = overrides(path, method, body);
      if (res !== undefined) return res;
    }
    if (path === '/v1/app/web/me') {
      return {
        device_id: 'dev_owner_1',
        owner_id: 'owner_1',
        device_name: 'Operator Browser',
        platform: 'web',
        capabilities: ['chat', 'approvals', 'canvas', 'config_admin'],
        csrf_token: 'csrf_token_live',
      };
    }
    if (path === '/v1/app/personas') {
      return {
        default_agent_id: 'main',
        personas: [{ id: 'main', name: 'Aura', is_default: true }],
      };
    }
    if (path.startsWith('/v1/app/projects')) {
      return { projects: [], general_session_count: 1 };
    }
    if (path === '/v1/app/commands') return { commands: [], groups: [] };
    if (path === '/v1/app/approvals') return { approvals: [] };
    if (path === '/v1/app/clarifications') return { clarifications: [] };
    if (path === '/v1/app/canvas/panels') return { panels: [] };
    if (path === '/v1/app/node/targets') return { targets: [] };
    if (path.startsWith('/v1/app/workspace/tree')) {
      return { root_label: 'aura', path: '', entries: [], truncated: false };
    }
    return {};
  };
}

describe('Web Workspace & Desktop Audit Regressions', () => {
  beforeEach(() => {
    resetTelemetryStateForTests();
  });

  afterEach(() => {
    cleanup();
    vi.useRealTimers();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  it('ModelsScreen emits routing.agent=primary, omits empty routes, nulls removed auxiliary route, and protects cross-section model references from pruning', async () => {
    const patches: Array<Record<string, unknown>> = [];
    const onApplyPatch = vi.fn(async (patch: Record<string, unknown>) => {
      patches.push(patch);
      return true;
    });

    const docNoAux = makeDoc({
      models: {
        providers: {
          openrouter: { protocol: 'openai_chat_compat', api_key_ref: 'vault://or_key' },
        },
        definitions: {
          openrouter_gpt_4_1: { provider: 'openrouter', model: 'gpt-4.1' },
          openrouter_reviewer_m: { provider: 'openrouter', model: 'reviewer-m' },
          openrouter_img_p: { provider: 'openrouter', model: 'img-p' },
          openrouter_img_fb: { provider: 'openrouter', model: 'img-fb' },
          openrouter_judge_m: { provider: 'openrouter', model: 'judge-m' },
          openrouter_embed_m: { provider: 'openrouter', model: 'embed-m' },
          openrouter_si_prop: { provider: 'openrouter', model: 'si-prop' },
          openrouter_si_rev: { provider: 'openrouter', model: 'si-rev' },
          openrouter_custom_r: { provider: 'openrouter', model: 'custom-r' },
          openrouter_stale_unused: { provider: 'openrouter', model: 'stale-unused' },
        },
        routing: { agent: 'default' },
      },
      model_routes: {
        custom_vision: { candidates: ['openrouter_custom_r'] },
      },
      reviewer: { model_route: 'openrouter_reviewer_m' },
      image_generation: { route: { primary: 'openrouter_img_p', fallbacks: ['openrouter_img_fb'] } },
      limitations: { eval: { judge_route: 'openrouter_judge_m' } },
      knowledge: { embedding: { model: 'openrouter_embed_m' } },
      self_improvement: {
        proposer_model_route: 'openrouter_si_prop',
        reviewer_model_route: 'openrouter_si_rev',
      },
    });

    const { rerender } = render(
      <ModelsScreen
        doc={docNoAux}
        secrets={[]}
        onApplyPatch={onApplyPatch}
        onTestConnection={vi.fn(async () => ({ ok: true, latency_ms: 10 }))}
      />,
    );

    fireEvent.click(screen.getByTestId('role-primary-gpt-4.1'));
    await waitFor(() => expect(patches.length).toBe(1));

    const primaryPatch = patches[0];
    expect((primaryPatch.models as Record<string, unknown>).routing).toMatchObject({ agent: 'primary' });
    const primaryRoutes = primaryPatch.model_routes as Record<string, unknown>;
    expect(primaryRoutes.default).toEqual({ candidates: ['openrouter_gpt_4_1'] });
    expect(primaryRoutes.primary).toEqual({ candidates: ['openrouter_gpt_4_1'] });
    expect('auxiliary' in primaryRoutes).toBe(false);

    const defsPatch = ((primaryPatch.models as Record<string, unknown>).definitions || {}) as Record<string, unknown>;
    expect(defsPatch.openrouter_stale_unused).toBeNull();
    expect(defsPatch.openrouter_reviewer_m).toBeUndefined();
    expect(defsPatch.openrouter_img_p).toBeUndefined();
    expect(defsPatch.openrouter_img_fb).toBeUndefined();
    expect(defsPatch.openrouter_judge_m).toBeUndefined();
    expect(defsPatch.openrouter_embed_m).toBeUndefined();
    expect(defsPatch.openrouter_si_prop).toBeUndefined();
    expect(defsPatch.openrouter_si_rev).toBeUndefined();
    expect(defsPatch.openrouter_custom_r).toBeUndefined();

    const docNoDefault = makeDoc({
      models: {
        providers: { openrouter: { protocol: 'openai_chat_compat' } },
        definitions: { openrouter_flash: { provider: 'openrouter', model: 'flash' } },
      },
      model_routes: {},
    });

    rerender(
      <ModelsScreen
        doc={docNoDefault}
        secrets={[]}
        onApplyPatch={onApplyPatch}
        onTestConnection={vi.fn(async () => ({ ok: true, latency_ms: 10 }))}
      />,
    );

    fireEvent.click(screen.getByTestId('role-fast-flash'));
    await waitFor(() => expect(patches.length).toBe(2));
    const fastOnlyRoutes = patches[1].model_routes as Record<string, unknown>;
    expect('default' in fastOnlyRoutes).toBe(false);
    expect('primary' in fastOnlyRoutes).toBe(false);
    expect(fastOnlyRoutes.auxiliary).toEqual({ candidates: ['openrouter_flash'] });

    const docRemoveLastFast = makeDoc({
      models: {
        providers: { openrouter: { protocol: 'openai_chat_compat' } },
        definitions: {
          openrouter_pro: { provider: 'openrouter', model: 'pro' },
          openrouter_flash: { provider: 'openrouter', model: 'flash' },
        },
        routing: { agent: 'primary', summarize: 'auxiliary' },
        adaptive: { enabled: true, fast_route: 'openrouter_flash', deep_route: 'openrouter_pro' },
      },
      model_routes: {
        default: { candidates: ['openrouter_pro'] },
        primary: { candidates: ['openrouter_pro'] },
        auxiliary: { candidates: ['openrouter_flash'] },
      },
    });

    rerender(
      <ModelsScreen
        doc={docRemoveLastFast}
        secrets={[]}
        onApplyPatch={onApplyPatch}
        onTestConnection={vi.fn(async () => ({ ok: true, latency_ms: 10 }))}
      />,
    );

    fireEvent.click(screen.getByTestId('role-fast-flash'));
    await waitFor(() => expect(patches.length).toBe(3));
    const removeAuxRoutes = patches[2].model_routes as Record<string, unknown>;
    expect(removeAuxRoutes.auxiliary).toBeNull();
  });

  it('PersonasScreen clears instructions and soul_file when saving inline soul, preserves them when empty, and strips hydrated soul from soul_file siblings', async () => {
    const patches: Array<Record<string, unknown>> = [];
    const onApplyPatch = vi.fn(async (patch: Record<string, unknown>) => {
      patches.push(patch);
      return true;
    });

    const doc = makeDoc({
      agents: {
        definitions: [
          {
            id: 'aura',
            name: 'Aura',
            instructions: 'Legacy system instructions',
            model_route: 'default',
            audience: 'owner',
            limits: { budget_tokens: 16000 },
          },
          {
            id: 'coder',
            name: 'Coder',
            soul_file: 'souls/coder.md',
            soul: 'Hydrated file soul that must not be echoed with soul_file',
            model_route: 'default',
            audience: 'owner',
            limits: { budget_tokens: 24000 },
          },
        ],
      },
    });

    render(<PersonasScreen doc={doc} onApplyPatch={onApplyPatch} />);

    fireEvent.change(screen.getByLabelText('Display Name'), { target: { value: 'Aura Renamed' } });
    fireEvent.click(screen.getByRole('button', { name: 'Save Persona' }));
    await waitFor(() => expect(patches.length).toBe(1));

    const firstDefs = ((patches[0].agents as { definitions: Array<Record<string, unknown>> }).definitions);
    expect(firstDefs[0]).toMatchObject({
      id: 'aura',
      name: 'Aura Renamed',
      soul: '',
      instructions: 'Legacy system instructions',
    });
    expect(firstDefs[1].soul_file).toBe('souls/coder.md');
    expect(firstDefs[1].soul).toBeUndefined();

    fireEvent.change(screen.getByLabelText(/Inline Persona Soul/i), {
      target: { value: '  Direct concise engineer  ' },
    });
    fireEvent.click(screen.getByRole('button', { name: 'Save Persona' }));
    await waitFor(() => expect(patches.length).toBe(2));

    const secondDefs = ((patches[1].agents as { definitions: Array<Record<string, unknown>> }).definitions);
    expect(secondDefs[0]).toMatchObject({
      id: 'aura',
      soul: 'Direct concise engineer',
      soul_file: '',
      instructions: '',
    });

    fireEvent.click(screen.getByRole('button', { name: 'Coder' }));
    fireEvent.change(screen.getByLabelText('Display Name'), { target: { value: 'Coder v2' } });
    fireEvent.click(screen.getByRole('button', { name: 'Save Persona' }));
    await waitFor(() => expect(patches.length).toBe(3));

    const thirdDefs = ((patches[2].agents as { definitions: Array<Record<string, unknown>> }).definitions);
    expect(thirdDefs[1]).toMatchObject({
      id: 'coder',
      name: 'Coder v2',
      soul: '',
      soul_file: 'souls/coder.md',
    });
  });

  it('ErrorBoundary delivers fatal render crash reports through retained authenticated transport after App unmount and clears transport on logout', async () => {
    const fetchSpy = vi.fn(async () => new Response('{}', { status: 200 }));
    vi.stubGlobal('fetch', fetchSpy);

    const bridge = new MockRuntimeBridge((path, method) => {
      if (path === '/v1/app/diagnostics/client-errors' && method === 'POST') {
        return { accepted: 1, deduplicated: 0, group_ids: ['grp_crash'] };
      }
      if (path === '/v1/app/web/logout' && method === 'POST') {
        return {};
      }
      return {};
    });
    bridge.setCsrfToken('csrf_valid_tok');
    const client = new AuraWorkspaceClient(bridge);

    function CrashableChild({ explode }: { explode: boolean }) {
      if (explode) {
        throw new Error('Fatal workspace render failure');
      }
      return <div>Mounted</div>;
    }

    const cleanupTelemetry = installGlobalTelemetry(client);
    const errSpy = vi.spyOn(console, 'error').mockImplementation(() => undefined);
    try {
      const { rerender } = render(
        <ErrorBoundary>
          <CrashableChild explode={false} />
        </ErrorBoundary>,
      );
      cleanupTelemetry();
      rerender(
        <ErrorBoundary>
          <CrashableChild explode />
        </ErrorBoundary>,
      );

      expect(screen.getByTestId('error-boundary-fallback')).toBeInTheDocument();
      await waitFor(() =>
        expect(
          bridge.calls.some(
            (c) =>
              c.path === '/v1/app/diagnostics/client-errors' &&
              JSON.stringify(c.body).includes('"kind":"render_crash"'),
          ),
        ).toBe(true),
      );
      expect(fetchSpy).not.toHaveBeenCalled();

      await client.logout();
      const sentAfterLogout = await reportClientError(
        { kind: 'render_crash', severity: 'fatal', title: 'After logout', message: 'post-logout' },
        { bypassDedupe: true },
      );
      expect(sentAfterLogout).toBe(true);
      expect(fetchSpy).toHaveBeenCalledTimes(1);
    } finally {
      errSpy.mockRestore();
    }
  });

  it('flushPendingDesktopCrash preserves pending-crash.json on upload failure and clears only after upload resolves', async () => {
    const crashPayload = {
      client_platform: 'desktop',
      kind: 'rust_panic',
      severity: 'fatal',
      title: 'Rust panic: boom',
      message: 'panic in tray',
      component: 'src/tray.rs:12:1',
    };

    const callOrder: string[] = [];
    const invokeMock = vi.fn(async (cmd: string) => {
      callOrder.push(`invoke:${cmd}`);
      if (cmd === 'diagnostics_peek_pending_crash') return crashPayload;
      return null;
    });

    const tauriBridge = new TauriRuntimeBridge({
      invoke: async <T,>(cmd: string) => (await invokeMock(cmd)) as T,
    });
    let shouldFailUpload = true;
    const transport = {
      bridge: tauriBridge,
      reportClientErrors: vi.fn(async () => {
        callOrder.push('upload');
        if (shouldFailUpload) {
          throw new Error('station unreachable');
        }
        return { accepted: 1 };
      }),
    };

    const failedResult = await flushPendingDesktopCrash(transport);
    expect(failedResult).toBe(false);
    expect(callOrder).toEqual(['invoke:diagnostics_peek_pending_crash', 'upload']);

    callOrder.length = 0;
    shouldFailUpload = false;
    const okResult = await flushPendingDesktopCrash(transport);
    expect(okResult).toBe(true);
    expect(callOrder).toEqual([
      'invoke:diagnostics_peek_pending_crash',
      'upload',
      'invoke:diagnostics_clear_pending_crash',
    ]);
  });

  it('ticks header Admin Mode countdown every 15s, refreshes on expiry, surfaces security update errors, and applies SessionPatchResponse security fields on project change', async () => {
    window.history.replaceState({}, '', '/');
    const baseNow = new Date('2026-12-21T10:00:00Z').getTime();
    vi.useFakeTimers({ shouldAdvanceTime: true });
    vi.setSystemTime(baseNow);

    const sessionId = 'main/app/sec-sess';
    const expiresAt = new Date(baseNow + 2 * 60_000).toISOString();
    let sessionListCount = 0;
    let expiredOnServer = false;

    const projectOps: ProjectView = {
      id: 'proj_ops',
      slug: 'ops',
      name: 'Ops Project',
      instructions: '',
      default_approval_mode: 'strict',
      default_sandbox_mode: 'enforce',
      color: 'cobalt',
      icon: 'terminal',
      pinned: false,
      archived: false,
      host_kind: 'none',
      online: true,
      manifest_drift: false,
      folders: [],
      session_count: 0,
      created_at: '2026-12-21T09:00:00Z',
      updated_at: '2026-12-21T09:00:00Z',
    };

    const bridge = new MockRuntimeBridge(
      makeBaseRoutes((path, method, body) => {
        if (path.startsWith('/v1/app/projects')) {
          return { projects: [projectOps], general_session_count: 1 };
        }
        if (path.startsWith('/v1/app/sessions') && method === 'GET' && !path.includes('/events')) {
          sessionListCount += 1;
          const sess: SessionListItem = {
            id: sessionId,
            agent_id: 'main',
            origin: 'app',
            title: 'Admin Session',
            created_at: '2026-12-21T09:00:00Z',
            updated_at: '2026-12-21T09:59:00Z',
            delivery_mode: 'queue',
            approval_mode: 'auto_safe',
            approval_source: 'config',
            sandbox_mode: expiredOnServer ? 'enforce' : 'none',
            sandbox_source: expiredOnServer ? 'config' : 'session',
            sandbox_mode_override: expiredOnServer ? '' : 'none',
            sandbox_expires_at: expiredOnServer ? '' : expiresAt,
          };
          return { sessions: [sess], has_more: false };
        }
        if (path.includes('/events')) {
          return { session_id: sessionId, events: [], has_more_before: false, oldest_seq: 0, latest_seq: 0 };
        }
        if (path === `/v1/app/sessions/${encodeURIComponent(sessionId)}` && method === 'PATCH') {
          const patch = body as Record<string, unknown>;
          if ('approval_mode' in patch) {
            return new AuraApiError(403, 'forbidden', 'Session security override denied');
          }
          if ('project_id' in patch) {
            return {
              session_id: sessionId,
              project_id: 'proj_ops',
              approval_mode: 'strict',
              approval_source: 'project',
              approval_mode_override: '',
              sandbox_mode: 'enforce',
              sandbox_source: 'project',
              sandbox_mode_override: '',
              sandbox_expires_at: '',
            };
          }
        }
        return undefined;
      }),
    );

    render(<App initialClient={new AuraWorkspaceClient(bridge)} />);

    await waitFor(() => expect(screen.getByTestId('header-admin-mode-badge')).toHaveTextContent('Admin · 2m · Lock'));

    await act(async () => {
      vi.advanceTimersByTime(61_000);
    });
    await waitFor(() => expect(screen.getByTestId('header-admin-mode-badge')).toHaveTextContent('Admin · 1m · Lock'));

    fireEvent.click(screen.getByRole('button', { name: /Tune/i }));
    fireEvent.click(screen.getByRole('button', { name: 'Bypass' }));
    await waitFor(() => expect(screen.getByText('Session security override denied')).toBeInTheDocument());

    expiredOnServer = true;
    const listBeforeExpiry = sessionListCount;
    await act(async () => {
      vi.advanceTimersByTime(65_000);
    });
    await waitFor(() => expect(sessionListCount).toBeGreaterThan(listBeforeExpiry));
    await waitFor(() => expect(screen.queryByTestId('header-admin-mode-badge')).not.toBeInTheDocument());

    fireEvent.click(screen.getByTestId('active-project-pill'));
    const opsItem = screen.getByRole('menuitemradio', { name: /Ops Project/i });
    fireEvent.click(opsItem);
    await waitFor(() => expect(screen.getByTestId('active-project-pill')).toHaveTextContent('Ops Project'));
    expect(screen.getByText(/· strict \(project\)/i)).toBeInTheDocument();
  });

  it('SecurityScreen refreshes live status on latestSecurityFrame and on sandbox TTL expiry, and Composer catches rejected security callbacks', async () => {
    const baseNow = new Date('2026-12-21T12:00:00Z').getTime();
    vi.useFakeTimers({ shouldAdvanceTime: true });
    vi.setSystemTime(baseNow);

    const shortExpiry = new Date(baseNow + 10_000).toISOString();
    let mode: 'none' | 'enforce' = 'none';
    let statusCalls = 0;

    const bridge = new MockRuntimeBridge((path, method) => {
      if (method === 'POST' && path === '/v1/app/operations/security.status') {
        statusCalls += 1;
        return {
          operation_id: 'security.status',
          data: {
            approval_mode: 'auto_safe',
            approval_source: 'config',
            sandbox_mode: mode,
            sandbox_source: mode === 'none' ? 'override' : 'config',
            sandbox_expires_at: mode === 'none' ? shortExpiry : '',
          },
        };
      }
      return {};
    });
    const client = new AuraWorkspaceClient(bridge);
    const doc = makeDoc({ security: { approval_mode: 'auto_safe', sandbox_mode: 'enforce' } });

    const { rerender } = render(
      <SecurityScreen
        client={client}
        doc={doc}
        passkeys={[]}
        latestSecurityFrame={null}
        onApplyPatch={vi.fn(async () => true)}
        onRegisterPasskey={vi.fn(async () => undefined)}
      />,
    );

    await waitFor(() => expect(screen.getByRole('button', { name: 'Lock Now' })).toBeInTheDocument());

    mode = 'enforce';
    const callsBeforeWs = statusCalls;
    rerender(
      <SecurityScreen
        client={client}
        doc={doc}
        passkeys={[]}
        latestSecurityFrame={{ stream: 'system', type: 'security.changed', ws_seq: 99, payload: {} }}
        onApplyPatch={vi.fn(async () => true)}
        onRegisterPasskey={vi.fn(async () => undefined)}
      />,
    );
    await waitFor(() => expect(statusCalls).toBeGreaterThan(callsBeforeWs));
    await waitFor(() => expect(screen.getByText('Sandbox Enforced')).toBeInTheDocument());

    mode = 'none';
    rerender(
      <SecurityScreen
        client={client}
        doc={doc}
        passkeys={[]}
        latestSecurityFrame={{ stream: 'system', type: 'security.changed', ws_seq: 100, payload: {} }}
        onApplyPatch={vi.fn(async () => true)}
        onRegisterPasskey={vi.fn(async () => undefined)}
      />,
    );
    await waitFor(() => expect(screen.getByRole('button', { name: 'Lock Now' })).toBeInTheDocument());

    mode = 'enforce';
    const callsBeforeExpiry = statusCalls;
    await act(async () => {
      vi.advanceTimersByTime(10_500);
    });
    await waitFor(() => expect(statusCalls).toBeGreaterThan(callsBeforeExpiry));
    await waitFor(() => expect(screen.getByText('Sandbox Enforced')).toBeInTheDocument());

    const rejectingSec = vi.fn(async () => {
      throw new Error('Cannot change sandbox');
    });
    render(
      <Composer
        sessionId="main/app/s1"
        turnActive={false}
        deliveryMode="queue"
        catalog={{ commands: [], groups: [] }}
        projects={[]}
        activeProject={null}
        nodeTargets={[]}
        onChangeProject={vi.fn()}
        onOpenNewProject={vi.fn()}
        onCheckNode={vi.fn()}
        onChangeDeliveryMode={vi.fn(async () => undefined)}
        onChangeSessionSecurity={rejectingSec}
        onUploadAttachment={vi.fn()}
        onSubmit={vi.fn(async () => undefined)}
        onCancelTurn={vi.fn(async () => undefined)}
        onOpenRewind={vi.fn()}
        onToggleTalk={vi.fn()}
      />,
    );

    fireEvent.click(screen.getByRole('button', { name: /Tune/i }));
    fireEvent.click(screen.getByRole('button', { name: 'Bypass' }));
    await waitFor(() => expect(screen.getByText('Cannot change sandbox')).toBeInTheDocument());
  });

  it('handles WS session.updated project metadata, session.deleted active switch, and empty turn_id stream clearing', async () => {
    window.history.replaceState({}, '', '/');
    const sessionA = 'main/app/s-alpha';
    const sessionB = 'main/app/s-beta';
    const projectAlpha: ProjectView = {
      id: 'proj_alpha',
      slug: 'alpha',
      name: 'Alpha Repo',
      instructions: '',
      color: 'emerald',
      icon: 'code',
      pinned: false,
      archived: false,
      host_kind: 'station',
      online: true,
      manifest_drift: false,
      folders: [
        {
          id: 'f1',
          alias: 'root',
          location: 'station',
          root_path: '/srv/alpha',
          read_only: false,
          is_primary: true,
          sandbox_posture: 'linux_landlock',
          online: true,
          manifest_drift: false,
          sort_order: 0,
          created_at: '2026-12-21T08:00:00Z',
          updated_at: '2026-12-21T08:00:00Z',
        },
      ],
      session_count: 0,
      created_at: '2026-12-21T08:00:00Z',
      updated_at: '2026-12-21T08:00:00Z',
    };

    const bridge = new MockRuntimeBridge(
      makeBaseRoutes((path, method) => {
        if (path.startsWith('/v1/app/projects')) {
          return { projects: [projectAlpha], general_session_count: 2 };
        }
        if (path.startsWith('/v1/app/sessions') && method === 'GET' && !path.includes('/events')) {
          return {
            sessions: [
              {
                id: sessionA,
                agent_id: 'main',
                origin: 'app',
                title: 'Alpha Chat',
                created_at: '2026-12-21T08:00:00Z',
                updated_at: '2026-12-21T08:01:00Z',
                delivery_mode: 'queue',
                project_id: null,
              },
              {
                id: sessionB,
                agent_id: 'main',
                origin: 'app',
                title: 'Beta Chat',
                created_at: '2026-12-21T08:00:00Z',
                updated_at: '2026-12-21T08:02:00Z',
                delivery_mode: 'queue',
                project_id: null,
              },
            ],
            has_more: false,
          };
        }
        if (path.includes(encodeURIComponent(sessionA)) && path.includes('/events')) {
          return {
            session_id: sessionA,
            events: [
              {
                ID: 'ev_a1',
                SessionID: sessionA,
                Sequence: 1,
                Kind: 'assistant.message',
                Author: 'assistant',
                Payload: { text: 'Alpha history line' },
              },
            ],
            has_more_before: false,
            oldest_seq: 1,
            latest_seq: 1,
          };
        }
        if (path.includes(encodeURIComponent(sessionB)) && path.includes('/events')) {
          return {
            session_id: sessionB,
            events: [
              {
                ID: 'ev_b1',
                SessionID: sessionB,
                Sequence: 1,
                Kind: 'assistant.message',
                Author: 'assistant',
                Payload: { text: 'Beta history line' },
              },
            ],
            has_more_before: false,
            oldest_seq: 1,
            latest_seq: 1,
          };
        }
        return undefined;
      }),
    );

    render(<App initialClient={new AuraWorkspaceClient(bridge)} />);
    await waitFor(() => expect(screen.getByText('Alpha history line')).toBeInTheDocument());
    await waitFor(() => expect(bridge.listeners).not.toBeNull());

    act(() => {
      bridge.emitFrame({
        ws_seq: 10,
        hub_epoch: 'ep-1',
        stream: 'chat',
        type: 'session.updated',
        session_id: sessionA,
        payload: { project_id: 'proj_alpha' },
      });
    });
    await waitFor(() => expect(screen.getByTestId('active-project-pill')).toHaveTextContent('Alpha Repo'));

    act(() => {
      bridge.emitFrame({
        ws_seq: 11,
        hub_epoch: 'ep-1',
        stream: 'chat',
        type: 'model.delta',
        session_id: sessionA,
        payload: { text: 'Streaming chunk ' },
      });
      bridge.emitFrame({
        ws_seq: 12,
        hub_epoch: 'ep-1',
        stream: 'chat',
        type: 'turn.message',
        session_id: sessionA,
        session_seq: 2,
        payload: {
          content: {
            role: 'model',
            parts: [{ text: 'Final settled reply' }],
          },
        },
      });
    });

    expect(screen.getByText('Final settled reply')).toBeInTheDocument();
    expect(screen.queryByText(/Streaming chunk/)).not.toBeInTheDocument();

    act(() => {
      bridge.emitFrame({
        ws_seq: 13,
        hub_epoch: 'ep-1',
        stream: 'chat',
        type: 'session.deleted',
        session_id: sessionA,
        payload: {},
      });
    });

    await waitFor(() => expect(screen.getByText('Beta history line')).toBeInTheDocument());
    expect(screen.queryByText('Final settled reply')).not.toBeInTheDocument();

    act(() => {
      bridge.emitFrame({
        ws_seq: 14,
        hub_epoch: 'ep-1',
        stream: 'chat',
        type: 'session.deleted',
        session_id: sessionB,
        payload: {},
      });
    });
    await waitFor(() => expect(screen.queryByText('Beta history line')).not.toBeInTheDocument());
  });

  it('SettingsHub auto-refreshes on remote config.updated when clean and shows non-destructive Reload banner when dirty', async () => {
    let rev = 1;
    let displayName = 'Aura One';
    const bridge = new MockRuntimeBridge((path) => {
      if (path === '/v1/app/config') {
        return makeDoc(
          {
            agents: {
              definitions: [{ id: 'aura', name: displayName, soul: 'Calm', model_route: 'default' }],
            },
          },
          rev,
        );
      }
      if (path === '/v1/app/config/schema') return { properties: {} };
      if (path === '/v1/app/secrets') return { secrets: [] };
      if (path === '/v1/app/secrets/legacy') return { count: 0, items: [] };
      if (path === '/v1/app/config/revisions') return { revisions: [] };
      if (path === '/v1/app/webauthn/credentials') return { credentials: [] };
      if (path === '/v1/app/avatars/profiles') return { profiles: [] };
      return {};
    });

    const client = new AuraWorkspaceClient(bridge);
    const { rerender } = render(
      <SettingsHub client={client} initialSection="personas" latestConfigFrame={null} />,
    );

    await waitFor(() => expect((screen.getByLabelText('Display Name') as HTMLInputElement).value).toBe('Aura One'));

    rev = 2;
    displayName = 'Aura Two';
    const frameClean: HubFrame = {
      ws_seq: 50,
      stream: 'system',
      type: 'config.updated',
      payload: { revision: 2 },
    };
    rerender(<SettingsHub client={client} initialSection="personas" latestConfigFrame={frameClean} />);

    await waitFor(() => expect((screen.getByLabelText('Display Name') as HTMLInputElement).value).toBe('Aura Two'));
    expect(screen.queryByTestId('remote-config-stale-banner')).not.toBeInTheDocument();

    const nameInput = screen.getByLabelText('Display Name') as HTMLInputElement;
    fireEvent.change(nameInput, { target: { value: 'Unsaved Operator Draft' } });
    expect(nameInput.value).toBe('Unsaved Operator Draft');

    rev = 3;
    displayName = 'Aura Three Remote';
    const frameDirty: HubFrame = {
      ws_seq: 51,
      stream: 'system',
      type: 'config.updated',
      payload: { revision: 3 },
    };
    rerender(<SettingsHub client={client} initialSection="personas" latestConfigFrame={frameDirty} />);

    await waitFor(() => expect(screen.getByTestId('remote-config-stale-banner')).toBeInTheDocument());
    expect(screen.getByTestId('remote-config-stale-banner')).toHaveTextContent('Settings updated elsewhere — Reload');
    expect((screen.getByLabelText('Display Name') as HTMLInputElement).value).toBe('Unsaved Operator Draft');

    fireEvent.click(screen.getByRole('button', { name: 'Reload' }));
    await waitFor(() =>
      expect((screen.getByLabelText('Display Name') as HTMLInputElement).value).toBe('Aura Three Remote'),
    );
    expect(screen.queryByTestId('remote-config-stale-banner')).not.toBeInTheDocument();
  });

  it('SettingsHub Reload discards dirty SchemaDomainPanel local drafts, renders remote values, and clears dirty state', async () => {
    let rev = 1;
    let poolCapMicros = 5_000_000;
    const bridge = new MockRuntimeBridge((path) => {
      if (path === '/v1/app/config') {
        return makeDoc(
          {
            models: { definitions: {} },
            usage: { daily_budget_micros: poolCapMicros },
          },
          rev,
        );
      }
      if (path === '/v1/app/config/schema') {
        return {
          properties: {
            usage: {
              type: 'object',
              'x-aura-label': 'Usage',
              properties: {
                daily_budget_micros: {
                  type: 'integer',
                  'x-aura-unit': 'usd_micros',
                  'x-aura-label': 'Pool Daily Cap',
                },
              },
            },
          },
        };
      }
      if (path === '/v1/app/secrets') return { secrets: [] };
      if (path === '/v1/app/secrets/legacy') return { count: 0, items: [] };
      if (path === '/v1/app/config/revisions') return { revisions: [] };
      if (path === '/v1/app/webauthn/credentials') return { credentials: [] };
      if (path === '/v1/app/avatars/profiles') return { profiles: [] };
      return {};
    });

    const client = new AuraWorkspaceClient(bridge);
    const { rerender } = render(
      <SettingsHub client={client} initialSection="models" latestConfigFrame={null} />,
    );

    const poolInput = (await screen.findByLabelText('Pool Daily Cap')) as HTMLInputElement;
    expect(poolInput.value).toBe('5');

    fireEvent.focus(poolInput);
    fireEvent.change(poolInput, { target: { value: '99' } });
    fireEvent.blur(poolInput);
    expect(poolInput.value).toBe('99');

    rev = 2;
    poolCapMicros = 25_000_000;
    const frameRemote: HubFrame = {
      ws_seq: 60,
      stream: 'system',
      type: 'config.updated',
      payload: { revision: 2 },
    };
    rerender(<SettingsHub client={client} initialSection="models" latestConfigFrame={frameRemote} />);

    await waitFor(() => expect(screen.getByTestId('remote-config-stale-banner')).toBeInTheDocument());
    expect((screen.getByLabelText('Pool Daily Cap') as HTMLInputElement).value).toBe('99');

    fireEvent.click(screen.getByRole('button', { name: 'Reload' }));
    await waitFor(() => expect((screen.getByLabelText('Pool Daily Cap') as HTMLInputElement).value).toBe('25'));
    expect(screen.queryByTestId('remote-config-stale-banner')).not.toBeInTheDocument();

    rev = 3;
    poolCapMicros = 40_000_000;
    const frameAfterReload: HubFrame = {
      ws_seq: 61,
      stream: 'system',
      type: 'config.updated',
      payload: { revision: 3 },
    };
    rerender(<SettingsHub client={client} initialSection="models" latestConfigFrame={frameAfterReload} />);

    await waitFor(() => expect((screen.getByLabelText('Pool Daily Cap') as HTMLInputElement).value).toBe('40'));
    expect(screen.queryByTestId('remote-config-stale-banner')).not.toBeInTheDocument();
  });

  it('SchemaFormRenderer preserves decimal and empty drafts on usd_micros and number inputs and accepts 0 and fractional Go durations', () => {
    const schema: JsonSchemaNode = {
      type: 'object',
      properties: {
        budget: { type: 'integer', 'x-aura-unit': 'usd_micros', 'x-aura-label': 'Budget USD' },
        ratio: { type: 'number', 'x-aura-label': 'Threshold Ratio' },
        timeout: { type: 'string', 'x-aura-widget': 'duration', 'x-aura-label': 'Timeout' },
      },
    };

    let latestValue: Record<string, unknown> = { budget: 1_500_000, ratio: 0.5, timeout: '30s' };
    function Harness() {
      const [val, setVal] = useState<Record<string, unknown>>(latestValue);
      return (
        <SchemaFormRenderer
          schema={schema}
          value={val}
          pointerPrefix="/test"
          secrets={[]}
          onChange={(next) => {
            latestValue = next as Record<string, unknown>;
            setVal(latestValue);
          }}
        />
      );
    }

    render(<Harness />);

    const budgetInput = screen.getByLabelText('Budget USD') as HTMLInputElement;
    fireEvent.focus(budgetInput);
    fireEvent.change(budgetInput, { target: { value: '' } });
    expect(budgetInput.value).toBe('');
    fireEvent.change(budgetInput, { target: { value: '0.' } });
    expect(budgetInput.value).toBe('0.');
    fireEvent.change(budgetInput, { target: { value: '1.0' } });
    expect(budgetInput.value).toBe('1.0');
    expect(latestValue.budget).toBe(1_000_000);
    fireEvent.blur(budgetInput);
    expect(budgetInput.value).toBe('1');

    const ratioInput = screen.getByLabelText('Threshold Ratio') as HTMLInputElement;
    fireEvent.focus(ratioInput);
    fireEvent.change(ratioInput, { target: { value: '' } });
    expect(ratioInput.value).toBe('');
    fireEvent.change(ratioInput, { target: { value: '0.' } });
    expect(ratioInput.value).toBe('0.');
    fireEvent.change(ratioInput, { target: { value: '0.25' } });
    expect(ratioInput.value).toBe('0.25');
    expect(latestValue.ratio).toBe(0.25);

    const durationInput = screen.getByLabelText('Timeout') as HTMLInputElement;
    fireEvent.change(durationInput, { target: { value: '0' } });
    expect(durationInput.getAttribute('aria-invalid')).toBe('false');
    fireEvent.change(durationInput, { target: { value: '1.5s' } });
    expect(durationInput.getAttribute('aria-invalid')).toBe('false');
    fireEvent.change(durationInput, { target: { value: '10d' } });
    expect(durationInput.getAttribute('aria-invalid')).toBe('true');
  });
});
