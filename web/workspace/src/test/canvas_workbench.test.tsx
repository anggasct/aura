import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { AuraWorkspaceClient } from '../api/client';
import type { CanvasPanel, ProjectView } from '../api/types';
import { CanvasSurface } from '../features/canvas/CanvasSurface';
import { CodingWorkbench } from '../features/workbench/CodingWorkbench';
import { MockRuntimeBridge } from './mockBridge';

describe('Interactive Canvas (A2UI v1 + Sandboxed MCP Apps) & Coding Workbench', () => {
  it('submits A2UI v1 forms with panel_version + Idempotency-Key and routes unlock_required to trusted chrome', async () => {
    const bridge = new MockRuntimeBridge((path, method) => {
      if (path === '/v1/app/canvas/panels/panel_a2ui/interact' && method === 'POST') {
        return {
          interaction_id: 'int_1',
          panel_version: 3,
          action_id: 'deploy_preview',
          submitted_turn: false,
          session_id: 'main/app/s1',
          tainted: false,
          unlock_required: true,
          operation_id: 'sessions.rewind',
          operation_input: { target: 'cp_1' },
          created_at: '2026-12-20T08:00:00Z',
        };
      }
      return {};
    });
    const client = new AuraWorkspaceClient(bridge);
    const onUnlockRequired = vi.fn();

    const panels: CanvasPanel[] = [
      {
        id: 'panel_a2ui',
        schema_version: 'a2ui.v1',
        title: 'Release Planner',
        status: 'active',
        version: 3,
        blueprint: {
          schema_version: 'a2ui.v1',
          root: {
            type: 'container',
            children: [
              {
                type: 'table',
                caption: 'Services',
                headers: ['Name', 'Status'],
                rows: [['api', 'healthy']],
                sortable: true,
                filterable: true,
              },
              {
                type: 'chart',
                title: 'Latency ms',
                chart_type: 'bar',
                series: [{ name: 'p95', points: [{ label: 'GET', value: 42 }] }],
              },
              {
                type: 'form',
                id: 'f1',
                action_id: 'deploy_preview',
                submit_label: 'Run Preview',
                children: [
                  { type: 'input', name: 'branch', label: 'Branch', input_kind: 'text', default_value: 'main' },
                ],
              },
            ],
          },
        },
      },
      {
        id: 'panel_mcp',
        schema_version: 'mcp_app.v1',
        title: 'External Visualizer',
        status: 'active',
        version: 1,
        mcp_app: {
          server: 'viz-mcp',
          resource_uri: 'ui://chart/1',
          html: '<p>Hello MCP</p>',
          sandbox: 'allow-scripts',
          csp: "default-src 'none'; script-src 'nonce-abc123'",
          csp_nonce: 'abc123',
          bridge_nonce: 'nonce_secret_999',
        },
      },
    ];

    render(
      <CanvasSurface
        client={client}
        panels={panels}
        activeSessionId="main/app/s1"
        onPanelUpdated={vi.fn()}
        onPanelDismissed={vi.fn()}
        onUnlockRequired={onUnlockRequired}
      />,
    );

    expect(screen.getAllByTestId('agent-panel-badge')).toHaveLength(2);
    expect(screen.getByText('Latency ms')).toBeInTheDocument();

    const iframe = screen.getByTestId('mcp-app-iframe-panel_mcp') as HTMLIFrameElement;
    expect(iframe.getAttribute('sandbox')).toBe('allow-scripts');
    expect(iframe.getAttribute('sandbox')).not.toContain('allow-same-origin');
    expect(iframe.getAttribute('referrerpolicy')).toBe('no-referrer');

    act(() => {
      window.dispatchEvent(
        new MessageEvent('message', {
          data: { type: 'aura.mcp_app.interact', bridge_nonce: 'forged_nonce', action_id: 'hack' },
          source: iframe.contentWindow,
        }),
      );
    });
    await waitFor(() =>
      expect(screen.getByText(/Blocked unauthenticated panel message/i)).toBeInTheDocument(),
    );
    expect(bridge.calls.some((c) => c.path.includes('panel_mcp'))).toBe(false);

    fireEvent.click(screen.getByRole('button', { name: 'Run Preview' }));
    await waitFor(() => expect(onUnlockRequired).toHaveBeenCalledTimes(1));

    const interactCall = bridge.calls.find((c) => c.path === '/v1/app/canvas/panels/panel_a2ui/interact');
    expect(interactCall?.headers['Idempotency-Key']).toBeTruthy();
    expect(interactCall?.body).toMatchObject({
      panel_version: 3,
      action_id: 'deploy_preview',
      payload: { branch: 'main' },
    });
  });

  it('renders Coding Workbench file tree, redacted file/diff viewer, tool logs, and /rewind preview+unlock flow', async () => {
    const bridge = new MockRuntimeBridge((path, method) => {
      if (path.startsWith('/v1/app/workspace/tree')) {
        return {
          root_label: 'aura',
          path: '',
          entries: [{ name: 'main.go', path: 'cmd/aura/main.go', kind: 'file', size_bytes: 120 }],
          truncated: false,
        };
      }
      if (path.startsWith('/v1/app/workspace/file')) {
        return {
          path: 'cmd/aura/main.go',
          content: 'package main\nconst key = "[REDACTED]"',
          size_bytes: 38,
          redacted: true,
        };
      }
      if (path.startsWith('/v1/app/workspace/diff')) {
        return {
          diff: '@@ -1 +1 @@\n-old\n+new',
          redacted: true,
          files: [{ path: 'cmd/aura/main.go', additions: 1, deletions: 1 }],
        };
      }
      if (path.startsWith('/v1/app/workspace/checkpoints')) {
        return {
          checkpoints: [
            {
              id: 'cp_turn_5',
              kind: 'pre_turn',
              label: 'Before refactor',
              diff_stat: '2 files changed',
              created_at: '2026-12-20T08:00:00Z',
            },
          ],
        };
      }
      if (path === '/v1/app/operations/sessions.rewind/preview' && method === 'POST') {
        return {
          operation_id: 'sessions.rewind',
          request_digest: 'r'.repeat(64),
          preview_digest: 'p'.repeat(64),
          lines: ['Will restore cmd/aura/main.go to cp_turn_5'],
          empty: false,
          unlock_required: true,
          risk: 'high',
          summary: 'Rewind workspace',
          input: { target: 'cp_turn_5' },
        };
      }
      return {};
    });

    const client = new AuraWorkspaceClient(bridge);
    const onConfirmRewind = vi.fn(async () => undefined);

    const activeProject: ProjectView = {
      id: 'proj_aura',
      slug: 'aura',
      name: 'Aura',
      instructions: '',
      color: 'cobalt',
      icon: 'code',
      pinned: true,
      archived: false,
      host_kind: 'station',
      online: true,
      manifest_drift: false,
      folders: [
        {
          id: 'fld_code',
          alias: 'code',
          location: 'station',
          root_path: '/srv/repos/aura',
          read_only: false,
          is_primary: true,
          sandbox_posture: 'linux_landlock',
          online: true,
          manifest_drift: false,
          sort_order: 0,
          created_at: '2026-12-20T08:00:00Z',
          updated_at: '2026-12-20T08:00:00Z',
        },
      ],
      session_count: 1,
      created_at: '2026-12-20T08:00:00Z',
      updated_at: '2026-12-20T08:00:00Z',
    };

    render(
      <CodingWorkbench
        client={client}
        sessionId="main/app/s1"
        activeProject={activeProject}
        toolLogs={[{ id: 't1', role: 'tool', toolName: 'go_test', content: 'PASS ok ./...' }]}
        onConfirmRewind={onConfirmRewind}
      />,
    );

    await waitFor(() => expect(screen.getByText('main.go')).toBeInTheDocument());
    fireEvent.click(screen.getByText('main.go'));
    await waitFor(() => expect(screen.getByTestId('workbench-file-viewer')).toHaveTextContent('[REDACTED]'));

    fireEvent.click(screen.getByRole('tab', { name: 'Diff' }));
    await waitFor(() => expect(screen.getByText('+new')).toBeInTheDocument());

    fireEvent.click(screen.getByRole('tab', { name: 'Tool Logs' }));
    expect(screen.getByText('PASS ok ./...')).toBeInTheDocument();

    fireEvent.click(screen.getByRole('tab', { name: '/rewind' }));
    await waitFor(() => expect(screen.getByTestId('checkpoint-cp_turn_5')).toBeInTheDocument());

    fireEvent.click(screen.getByRole('button', { name: 'Preview Rewind' }));
    await waitFor(() => expect(screen.getByTestId('rewind-preview-card')).toBeInTheDocument());
    const previewCall = bridge.calls.find((c) => c.path === '/v1/app/operations/sessions.rewind/preview');
    expect(previewCall?.body).toEqual({ input: { target: 'cp_turn_5' }, session_id: 'main/app/s1' });
    fireEvent.click(screen.getByRole('button', { name: /Unlock & Execute Rewind/i }));
    await waitFor(() => expect(onConfirmRewind).toHaveBeenCalledTimes(1));
  });
});
