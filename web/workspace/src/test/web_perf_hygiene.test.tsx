import { afterEach, describe, expect, it, vi } from 'vitest';
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { App } from '../App';
import { AuraWorkspaceClient } from '../api/client';
import { WebRuntimeBridge } from '../platform/bridge';
import { WS_CLOSE_TOO_MANY_SOCKETS, WebSocketRealtimeClient, type RealtimeStatus } from '../platform/ws';
import { CodingWorkbench } from '../features/workbench/CodingWorkbench';
import { OperationsHubScreen } from '../features/ops/OperationsHubScreen';
import { SettingsHub } from '../features/settings/SettingsHub';
import { MockRuntimeBridge } from './mockBridge';

describe('Web / Desktop API & Runtime Performance Hygiene', () => {
  afterEach(() => {
    vi.useRealTimers();
    vi.restoreAllMocks();
    window.history.replaceState({}, '', '/');
  });

  it('stops reconnecting permanently when WebSocket closes with 4008 (too_many_sockets)', () => {
    vi.useFakeTimers();
    const statuses: RealtimeStatus[] = [];
    const createdSockets: Array<{ onclose: ((e: CloseEvent) => void) | null; close: ReturnType<typeof vi.fn> }> = [];

    class FakeWebSocket {
      static OPEN = 1;
      readyState = 1;
      binaryType = 'blob';
      onopen: (() => void) | null = null;
      onmessage: ((e: MessageEvent) => void) | null = null;
      onclose: ((e: CloseEvent) => void) | null = null;
      onerror: (() => void) | null = null;
      close = vi.fn();
      send = vi.fn();
      constructor(_url: string) {
        createdSockets.push(this);
      }
    }

    vi.stubGlobal('WebSocket', FakeWebSocket);
    const ws = new WebSocketRealtimeClient(
      {
        onFrame: vi.fn(),
        onStatusChange: (st) => statuses.push(st),
      },
      () => 'ws://localhost:8285/v1/app/realtime',
    );

    expect(createdSockets).toHaveLength(1);
    createdSockets[0].onclose?.({ code: WS_CLOSE_TOO_MANY_SOCKETS } as CloseEvent);
    vi.advanceTimersByTime(60_000);

    expect(createdSockets).toHaveLength(1);
    expect(statuses[statuses.length - 1]).toBe('closed');
    ws.close();
  });

  it('aborts hung fetch requests in WebRuntimeBridge on timeoutMs and caller AbortSignal', async () => {
    vi.useFakeTimers();
    const fetchMock = vi.fn((_input: RequestInfo | URL, init?: RequestInit) => {
      return new Promise<Response>((_resolve, reject) => {
        init?.signal?.addEventListener('abort', () => {
          reject(init.signal?.reason ?? new DOMException('Aborted', 'AbortError'));
        });
      });
    });
    vi.stubGlobal('fetch', fetchMock);

    const bridge = new WebRuntimeBridge();
    const timeoutErr = bridge.requestRaw('/v1/app/config', { timeoutMs: 250 }).catch((err) => err);
    await vi.advanceTimersByTimeAsync(300);
    const tErr = await timeoutErr;
    expect(tErr).toBeInstanceOf(DOMException);
    expect((tErr as DOMException).name).toBe('TimeoutError');

    const callerCtrl = new AbortController();
    const abortErr = bridge.requestRaw('/v1/app/config', { signal: callerCtrl.signal, timeoutMs: 10_000 }).catch((err) => err);
    callerCtrl.abort(new DOMException('Caller cancelled', 'AbortError'));
    const aErr = await abortErr;
    expect(aErr).toBeInstanceOf(DOMException);
    expect((aErr as DOMException).name).toBe('AbortError');
  });

  it('debounces CodingWorkbench worktree diff input and skips refetch on unchanged project id', async () => {
    vi.useFakeTimers();
    const diffCalls: string[] = [];
    const bridge = new MockRuntimeBridge((path) => {
      if (path.startsWith('/v1/app/workspace/diff')) {
        diffCalls.push(path);
        return { folder: 'repo', diff: 'diff --git a/a.go b/a.go', files: [] };
      }
      return {};
    });

    const project = {
      id: 'proj_1',
      slug: 'aura',
      name: 'Aura',
      instructions: '',
      color: 'cobalt' as const,
      icon: 'folder' as const,
      pinned: false,
      archived: false,
      folders: [
        {
          id: 'f1',
          alias: 'repo',
          location: 'station' as const,
          root_path: '/repo',
          read_only: false,
          is_primary: true,
          sandbox_posture: 'linux_landlock' as const,
          online: true,
          manifest_drift: false,
          sort_order: 0,
          created_at: '2026-12-22T00:00:00Z',
          updated_at: '2026-12-22T00:00:00Z',
        },
      ],
      host_kind: 'station' as const,
      online: true,
      manifest_drift: false,
      session_count: 1,
      created_at: '2026-12-22T00:00:00Z',
      updated_at: '2026-12-22T00:00:00Z',
    };

    const client = new AuraWorkspaceClient(bridge);
    const { rerender } = render(
      <CodingWorkbench
        client={client}
        sessionId="sess_1"
        activeProject={project}
        initialTab="diff"
        toolLogs={[]}
        onConfirmRewind={vi.fn(async () => undefined)}
      />,
    );

    await act(async () => {
      await Promise.resolve();
    });
    expect(diffCalls).toHaveLength(1);

    rerender(
      <CodingWorkbench
        client={client}
        sessionId="sess_1"
        activeProject={{ ...project }}
        initialTab="diff"
        toolLogs={[]}
        onConfirmRewind={vi.fn(async () => undefined)}
      />,
    );
    await act(async () => {
      await Promise.resolve();
    });
    expect(diffCalls).toHaveLength(1);

    const worktreeInput = screen.getByPlaceholderText(/worktree/i);
    fireEvent.change(worktreeInput, { target: { value: 'feat-a' } });
    fireEvent.change(worktreeInput, { target: { value: 'feat-ab' } });
    fireEvent.change(worktreeInput, { target: { value: 'feat-abc' } });

    expect(diffCalls).toHaveLength(1);
    await act(async () => {
      await vi.advanceTimersByTimeAsync(260);
    });
    expect(diffCalls).toHaveLength(2);
    expect(diffCalls[1]).toContain('worktree=feat-abc');
  });

  it('fetches reviewer status only once on OperationsHubScreen mount', async () => {
    let reviewerCalls = 0;
    const bridge = new MockRuntimeBridge((path, _method, body) => {
      if (
        path.includes('reviewer.status') ||
        (path.includes('/operations') && JSON.stringify(body || {}).includes('reviewer.status'))
      ) {
        reviewerCalls += 1;
        return {
          ok: true,
          data: { paused: false },
          lines: [],
        };
      }
      return {};
    });

    render(
      <OperationsHubScreen
        client={new AuraWorkspaceClient(bridge)}
        me={{
          device_id: 'dev_1',
          device_name: 'Web',
          owner_id: 'owner',
          platform: 'web',
          capabilities: ['chat', 'config_admin'],
          csrf_token: 'csrf',
          session_id: 'ws_1',
          passkey_enrolled: true,
        }}
        approvals={[]}
        clarifications={[]}
        nodeTargets={[]}
        activeSessionId="sess_1"
        initialTab="reviewer"
        onResolveApproval={vi.fn(async () => undefined)}
        onAnswerClarification={vi.fn(async () => undefined)}
        onDesktopPanic={vi.fn(async () => undefined)}
      />,
    );
    await waitFor(() => expect(reviewerCalls).toBe(1));
    await new Promise((r) => setTimeout(r, 30));
    expect(reviewerCalls).toBe(1);
  });

  it('scopes SettingsHub fetches on mount without duplicate calls and invalidates cached aux data after config.updated', async () => {
    const counts = new Map<string, number>();
    let rev = 1;
    const bridge = new MockRuntimeBridge((path) => {
      counts.set(path, (counts.get(path) || 0) + 1);
      if (path === '/v1/app/config') {
        return {
          active_revision: rev,
          global_revision: rev,
          node_local_revision: 0,
          config_mode: 'ui',
          safe_mode: false,
          pending_restart: false,
          pending_restart_fields: [],
          etag: `"rev-${rev}"`,
          config: {},
          provenance: {},
        };
      }
      if (path === '/v1/app/config/schema') return { properties: {} };
      if (path === '/v1/app/secrets') return { secrets: [] };
      if (path === '/v1/app/secrets/legacy') return { count: 0, items: [] };
      if (path.startsWith('/v1/app/config/revisions')) return { revisions: [{ revision: rev, reason: 'update', created_at: '2026-12-22T00:00:00Z' }] };
      return {};
    });

    const client = new AuraWorkspaceClient(bridge);
    const { rerender } = render(<SettingsHub client={client} initialSection="models" latestConfigFrame={null} />);
    await waitFor(() => expect(counts.get('/v1/app/config')).toBe(1));
    await new Promise((r) => setTimeout(r, 20));

    expect(counts.get('/v1/app/config/schema')).toBe(1);
    expect(counts.get('/v1/app/secrets')).toBe(1);
    expect(counts.get('/v1/app/secrets/legacy')).toBe(1);
    expect(counts.get('/v1/app/config/revisions?limit=50') || 0).toBe(0);
    expect(counts.get('/v1/app/web/auth/credentials') || 0).toBe(0);
    expect(counts.get('/v1/app/avatars/profiles') || 0).toBe(0);

    fireEvent.click(screen.getByRole('button', { name: /Revisions/i }));
    await waitFor(() => expect(counts.get('/v1/app/config/revisions?limit=50')).toBe(1));

    fireEvent.click(screen.getByRole('button', { name: /Models & Budget/i }));
    rev = 2;
    rerender(
      <SettingsHub
        client={client}
        initialSection="models"
        latestConfigFrame={{
          stream: 'system',
          type: 'config.updated',
          ws_seq: 10,
          hub_epoch: 'ep1',
          payload: { revision: 2 },
        }}
      />,
    );
    await waitFor(() => expect(counts.get('/v1/app/config')).toBe(2));

    fireEvent.click(screen.getByRole('button', { name: /Revisions/i }));
    await waitFor(() => expect(counts.get('/v1/app/config/revisions?limit=50')).toBe(2));
  });

  it('hydrates workspace exactly once after signing in from LoginScreen', async () => {
    window.history.replaceState({}, '', '/login');
    let meCalls = 0;
    let sessionsCalls = 0;
    const bridge = new MockRuntimeBridge((path, method) => {
      if (path === '/v1/app/web/qr-login/start' && method === 'POST') {
        return {
          request_id: 'qr_1',
          qr_uri: 'aura://web-login?id=qr_1',
          verification_code: '123456',
          expires_at: new Date(Date.now() + 180_000).toISOString(),
        };
      }
      if (path === '/v1/app/web/cli-login/redeem' && method === 'POST') {
        return { ok: true, csrf_token: 'csrf_1', passkey_enrolled: true };
      }
      if (path === '/v1/app/web/me' && method === 'GET') {
        meCalls += 1;
        return {
          device_id: 'dev_web_1',
          device_name: 'Browser',
          owner_id: 'owner',
          platform: 'web',
          capabilities: ['chat', 'config_admin'],
          csrf_token: 'csrf_1',
          session_id: 'ws_1',
          passkey_enrolled: true,
        };
      }
      if (path.startsWith('/v1/app/sessions')) {
        sessionsCalls += 1;
        return { sessions: [] };
      }
      if (path === '/v1/app/projects') return { projects: [] };
      if (path === '/v1/app/personas') return { personas: [] };
      if (path === '/v1/app/approvals') return { approvals: [] };
      if (path === '/v1/app/clarifications') return { clarifications: [] };
      if (path === '/v1/app/nodes/targets') return { targets: [] };
      if (path === '/v1/app/operations') return { operations: [] };
      if (path === '/v1/app/commands') return { commands: [] };
      return {};
    });

    render(<App initialClient={new AuraWorkspaceClient(bridge)} />);
    await waitFor(() => expect(screen.getByText(/Use recovery code/i)).toBeInTheDocument());
    if (!screen.queryByTestId('recovery-code-drawer')) {
      fireEvent.click(screen.getByText(/Use recovery code/i));
    }
    const codeInput = screen.getByLabelText('Station CLI Recovery Code');
    fireEvent.change(codeInput, { target: { value: 'AAAA1111-BBBB2222' } });
    fireEvent.click(screen.getByTestId('redeem-recovery-btn'));

    await waitFor(() => expect(meCalls).toBe(1));
    await new Promise((r) => setTimeout(r, 40));
    expect(meCalls).toBe(1);
    expect(sessionsCalls).toBe(1);
  });
});
