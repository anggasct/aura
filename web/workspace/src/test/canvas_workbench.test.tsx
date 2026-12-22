import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { AuraWorkspaceClient } from '../api/client';
import type { CanvasPanel, ProjectView } from '../api/types';
import { CanvasSurface } from '../features/canvas/CanvasSurface';
import { buildSandboxedSrcDoc } from '../features/canvas/MCPAppFrame';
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

    fireEvent.click(screen.getByRole('tab', { name: 'Checkpoints' }));
    await waitFor(() => expect(screen.getByTestId('checkpoint-cp_turn_5')).toBeInTheDocument());

    fireEvent.click(screen.getByRole('button', { name: 'Preview Rewind' }));
    await waitFor(() => expect(screen.getByTestId('rewind-preview-card')).toBeInTheDocument());
    const previewCall = bridge.calls.find((c) => c.path === '/v1/app/operations/sessions.rewind/preview');
    expect(previewCall?.body).toEqual({ input: { target: 'cp_turn_5' }, session_id: 'main/app/s1' });
    fireEvent.click(screen.getByRole('button', { name: /Unlock & Execute Rewind/i }));
    await waitFor(() => expect(onConfirmRewind).toHaveBeenCalledTimes(1));
  });

  it('injects CSP-nonced bridge_nonce bootstrap in MCPAppFrame, preserves full HTML docs, and enforces fail-closed round-trip', async () => {
    const bridge = new MockRuntimeBridge((path, method) => {
      if (path === '/v1/app/canvas/panels/panel_mcp_rt/interact' && method === 'POST') {
        return {
          interaction_id: 'int_mcp_1',
          panel_version: 2,
          action_id: 'drilldown',
          submitted_turn: true,
          session_id: 'main/app/s1',
          tainted: true,
          taint_source: 'mcp_app',
          created_at: '2026-12-21T10:00:00Z',
        };
      }
      return {};
    });
    const client = new AuraWorkspaceClient(bridge);

    const fullDocDescriptor = {
      server: 'analytics-mcp',
      resource_uri: 'ui://analytics/overview',
      html: '<!DOCTYPE html><html lang="en"><head data-app="1"><title>Analytics</title></head><body><div id="root">Chart</div></body></html>',
      sandbox: 'allow-scripts',
      csp: "default-src 'none'; script-src 'nonce-cspnonce123456'",
      csp_nonce: 'cspnonce123456',
      bridge_nonce: 'bridgenonce_valid_999',
      allowed_actions: ['drilldown', 'bad</script><script>alert(1)'],
    };

    const wrappedFullDoc = buildSandboxedSrcDoc(fullDocDescriptor);
    expect(wrappedFullDoc.startsWith('<!DOCTYPE html><html lang="en"><head data-app="1">')).toBe(true);
    expect(wrappedFullDoc).toContain('<meta http-equiv="Content-Security-Policy"');
    expect(wrappedFullDoc).toContain('<script nonce="cspnonce123456" data-aura-mcp-bridge="1">');
    expect(wrappedFullDoc).toContain('window.__AURA_MCP_BRIDGE__');
    expect(wrappedFullDoc).toContain('"bridgenonce_valid_999"');
    expect(wrappedFullDoc).not.toContain('<body><!DOCTYPE html>');
    expect(wrappedFullDoc).not.toContain('bad</script>');
    expect(wrappedFullDoc.match(/<html\b/gi)?.length).toBe(1);
    expect(wrappedFullDoc.match(/<body\b/gi)?.length).toBe(1);

    const noHeadDoc = buildSandboxedSrcDoc({
      ...fullDocDescriptor,
      html: '<html><body><p>No explicit head</p></body></html>',
    });
    expect(noHeadDoc).toMatch(/^<html><head><meta charset="utf-8"><meta http-equiv="Content-Security-Policy"/);
    expect(noHeadDoc.match(/<html\b/gi)?.length).toBe(1);

    const alreadyBootstrapped = buildSandboxedSrcDoc({
      ...fullDocDescriptor,
      html: '<!DOCTYPE html><html><head><script nonce="cspnonce123456" data-aura-mcp-bridge="1">/*server*/</script></head><body><p>Go</p></body></html>',
    });
    expect(alreadyBootstrapped.match(/data-aura-mcp-bridge="1"/g)?.length).toBe(1);

    const panels: CanvasPanel[] = [
      {
        id: 'panel_mcp_rt',
        schema_version: 'mcp_app.v1',
        title: 'Analytics MCP App',
        status: 'active',
        tainted: true,
        version: 2,
        mcp_app: fullDocDescriptor,
      },
    ];

    render(
      <CanvasSurface
        client={client}
        panels={panels}
        activeSessionId="main/app/s1"
        onPanelUpdated={vi.fn()}
        onPanelDismissed={vi.fn()}
        onUnlockRequired={vi.fn()}
      />,
    );

    const iframe = screen.getByTestId('mcp-app-iframe-panel_mcp_rt') as HTMLIFrameElement;
    expect(iframe.getAttribute('srcdoc')).toContain('bridgenonce_valid_999');

    act(() => {
      window.dispatchEvent(
        new MessageEvent('message', {
          data: { type: 'aura.mcp_app.interact', action_id: 'drilldown', payload: { range: '7d' } },
          source: iframe.contentWindow,
          origin: 'null',
        }),
      );
    });
    await waitFor(() =>
      expect(screen.getByText(/Blocked unauthenticated panel message/i)).toBeInTheDocument(),
    );
    expect(bridge.calls).toHaveLength(0);

    act(() => {
      window.dispatchEvent(
        new MessageEvent('message', {
          data: {
            type: 'aura.mcp_app.interact',
            bridge_nonce: 'bridgenonce_valid_999',
            action_id: 'drilldown',
            payload: { range: '7d' },
          },
          source: iframe.contentWindow,
          origin: 'https://evil.example',
        }),
      );
    });
    await waitFor(() =>
      expect(screen.getByText(/Blocked panel message from unexpected origin/i)).toBeInTheDocument(),
    );
    expect(bridge.calls).toHaveLength(0);

    act(() => {
      window.dispatchEvent(
        new MessageEvent('message', {
          data: {
            type: 'aura.mcp_app.interact',
            bridge_nonce: 'bridgenonce_valid_999',
            action_id: 'undeclared_action',
            payload: {},
          },
          source: iframe.contentWindow,
          origin: 'null',
        }),
      );
    });
    await waitFor(() =>
      expect(screen.getByText(/Blocked undeclared panel action/i)).toBeInTheDocument(),
    );
    expect(bridge.calls).toHaveLength(0);

    act(() => {
      window.dispatchEvent(
        new MessageEvent('message', {
          data: {
            type: 'aura.mcp_app.interact',
            bridge_nonce: 'bridgenonce_valid_999',
            action_id: 'drilldown',
            payload: { range: '7d' },
          },
          source: iframe.contentWindow,
          origin: 'null',
        }),
      );
    });
    await waitFor(() => expect(bridge.calls).toHaveLength(1));
    expect(bridge.calls[0]?.path).toBe('/v1/app/canvas/panels/panel_mcp_rt/interact');
    expect(bridge.calls[0]?.body).toMatchObject({
      panel_version: 2,
      action_id: 'drilldown',
      bridge_nonce: 'bridgenonce_valid_999',
      payload: { range: '7d' },
    });
  });

  it('sends empty object for A2UI action_button and renders horizontal containers as flex row', async () => {
    const bridge = new MockRuntimeBridge((path, method) => {
      if (path === '/v1/app/canvas/panels/panel_a2ui_btn/interact' && method === 'POST') {
        return {
          interaction_id: 'int_btn_1',
          panel_version: 1,
          action_id: 'run_summary',
          submitted_turn: true,
          session_id: 'main/app/s1',
          tainted: true,
          created_at: '2026-12-21T10:00:00Z',
        };
      }
      return {};
    });
    const client = new AuraWorkspaceClient(bridge);

    const panels: CanvasPanel[] = [
      {
        id: 'panel_a2ui_btn',
        schema_version: 'a2ui.v1',
        title: 'Quick Actions',
        status: 'active',
        version: 1,
        blueprint: {
          schema_version: 'a2ui.v1',
          root: {
            type: 'container',
            title: 'Toolbar',
            direction: 'horizontal',
            children: [
              { type: 'badge', label: 'Ready', tone: 'ok' },
              {
                type: 'action_button',
                action_id: 'run_summary',
                label: 'Run Summary',
                style: 'primary',
                prompt: 'Summarize today metrics',
              },
            ],
          },
        },
      },
    ];

    const { container } = render(
      <CanvasSurface
        client={client}
        panels={panels}
        activeSessionId="main/app/s1"
        onPanelUpdated={vi.fn()}
        onPanelDismissed={vi.fn()}
        onUnlockRequired={vi.fn()}
      />,
    );

    const rowContainer = container.querySelector('[data-a2ui-direction="horizontal"]') as HTMLElement | null;
    expect(rowContainer).not.toBeNull();
    expect(rowContainer?.style.flexDirection).toBe('row');

    fireEvent.click(screen.getByRole('button', { name: 'Run Summary' }));
    await waitFor(() => expect(bridge.calls).toHaveLength(1));
    expect(bridge.calls[0]?.body).toMatchObject({
      panel_version: 1,
      action_id: 'run_summary',
      payload: {},
    });
    expect((bridge.calls[0]?.body as { payload?: Record<string, unknown> })?.payload).toEqual({});
  });

  it('renders all 9 legacy v1 CanvasComponent types and wires checklist/actions to actionCanvasPanel', async () => {
    const updatedPanel: CanvasPanel = {
      id: 'panel_legacy_all',
      schema_version: 'legacy',
      title: 'Release Status',
      status: 'active',
      version: 2,
      components: [],
    };
    const bridge = new MockRuntimeBridge((path, method) => {
      if (path === '/v1/app/canvas/panels/panel_legacy_all/action' && method === 'POST') {
        return { panel: updatedPanel, submitted_turn: false };
      }
      return {};
    });
    const client = new AuraWorkspaceClient(bridge);
    const onPanelUpdated = vi.fn();
    const onPanelDismissed = vi.fn();

    const legacyPanel: CanvasPanel = {
      id: 'panel_legacy_all',
      schema_version: 'legacy',
      title: 'Release Status',
      subtitle: 'All 9 legacy components',
      status: 'active',
      version: 1,
      components: [
        { type: 'text', markdown: 'Legacy **markdown** body' },
        { type: 'callout', title: 'Heads up', body: 'Canary rollout active', tone: 'warn' },
        {
          type: 'metric_row',
          items: [{ label: 'Error Rate', value: '0.02%', delta: '-0.01%', tone: 'ok' }],
        },
        {
          type: 'progress',
          label: 'Build Pipeline',
          current: 3,
          total: 4,
          detail: 'Running integration suite',
          tone: 'ok',
        },
        {
          type: 'progress',
          label: 'Indexing',
          indeterminate: true,
        },
        {
          type: 'checklist',
          id: 'chk_release',
          title: 'Pre-flight',
          interactive: true,
          items: [
            { id: 'item_1', label: 'Verify migrations', checked: false, status: 'running', detail: 'Schema v12' },
            { id: 'item_2', label: 'Sign artifacts', checked: true, status: 'done' },
          ],
        },
        {
          type: 'key_value',
          rows: [{ key: 'Commit', value: '96763e0f', mono: true, tone: 'ok' }],
        },
        {
          type: 'table',
          caption: 'Deploy Targets',
          headers: ['Region', 'Version'],
          rows: [['us-east', 'v1.4.2']],
        },
        { type: 'divider' },
        {
          type: 'actions',
          buttons: [
            { id: 'btn_promote', label: 'Promote', style: 'primary', action_type: 'prompt', prompt: 'Promote release' },
            { id: 'btn_docs', label: 'View Runbook', action_type: 'open_url', url: 'https://docs.example.com/runbook' },
            { id: 'btn_bad_url', label: 'Blocked Link', action_type: 'open_url', url: 'javascript:alert(1)' },
            { id: 'btn_dismiss', label: 'Dismiss Card', style: 'danger', action_type: 'dismiss' },
          ],
        },
      ],
    };

    const { container } = render(
      <CanvasSurface
        client={client}
        panels={[legacyPanel]}
        activeSessionId="main/app/s1"
        onPanelUpdated={onPanelUpdated}
        onPanelDismissed={onPanelDismissed}
        onUnlockRequired={vi.fn()}
      />,
    );

    expect(screen.getByText('markdown')).toBeInTheDocument();
    expect(screen.getByText('Heads up')).toBeInTheDocument();
    expect(screen.getByText('Canary rollout active')).toBeInTheDocument();
    expect(screen.getByText('Error Rate')).toBeInTheDocument();
    expect(screen.getByText('0.02%')).toBeInTheDocument();
    expect(screen.getByText('-0.01%')).toBeInTheDocument();
    expect(screen.getByRole('progressbar', { name: 'Build Pipeline' })).toHaveAttribute('aria-valuenow', '75');
    expect(screen.getByText('3/4 · 75%')).toBeInTheDocument();
    expect(screen.getByRole('progressbar', { name: 'Indexing' })).toBeInTheDocument();
    expect(screen.getByText('Pre-flight')).toBeInTheDocument();
    expect(screen.getByText('1/2')).toBeInTheDocument();
    expect(screen.getByText('Commit')).toBeInTheDocument();
    expect(screen.getByText('96763e0f')).toBeInTheDocument();
    expect(screen.getByText('Deploy Targets')).toBeInTheDocument();
    expect(screen.getByText('us-east')).toBeInTheDocument();
    expect(container.querySelector('hr')).not.toBeNull();

    const safeLink = screen.getByRole('link', { name: 'View Runbook' });
    expect(safeLink).toHaveAttribute('href', 'https://docs.example.com/runbook');
    expect(safeLink).toHaveAttribute('rel', 'noopener noreferrer');
    expect(screen.getByRole('button', { name: 'Blocked Link' })).toBeDisabled();

    fireEvent.click(screen.getByRole('checkbox', { name: /Verify migrations/i }));
    await waitFor(() => expect(onPanelUpdated).toHaveBeenCalledTimes(1));
    expect(bridge.calls[0]).toMatchObject({
      path: '/v1/app/canvas/panels/panel_legacy_all/action',
      method: 'POST',
      body: {
        action_type: 'toggle_checklist',
        checklist_id: 'chk_release',
        item_id: 'item_1',
        checked: true,
        session_id: 'main/app/s1',
      },
    });

    fireEvent.click(screen.getByRole('button', { name: 'Promote' }));
    await waitFor(() => expect(bridge.calls).toHaveLength(2));
    expect(bridge.calls[1]).toMatchObject({
      path: '/v1/app/canvas/panels/panel_legacy_all/action',
      method: 'POST',
      body: {
        action_type: 'prompt',
        button_id: 'btn_promote',
        session_id: 'main/app/s1',
      },
    });

    fireEvent.click(screen.getByRole('button', { name: 'Dismiss Card' }));
    await waitFor(() => expect(onPanelDismissed).toHaveBeenCalledWith('panel_legacy_all'));
    expect(bridge.calls[2]).toMatchObject({
      path: '/v1/app/canvas/panels/panel_legacy_all/action',
      method: 'POST',
      body: {
        action_type: 'dismiss',
        session_id: 'main/app/s1',
      },
    });
  });
});
