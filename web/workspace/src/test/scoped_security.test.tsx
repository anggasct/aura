import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { AuraWorkspaceClient } from '../api/client';
import type { ConfigDocumentResponse, ProjectView } from '../api/types';
import { Composer } from '../features/chat/Composer';
import { ProjectsSettingsScreen } from '../features/settings/ProjectsSettingsScreen';
import { SecurityScreen } from '../features/settings/SecurityScreen';
import { MockRuntimeBridge } from './mockBridge';

afterEach(() => {
  cleanup();
});

describe('Scoped Sandbox & Approval Modes (Web UI)', () => {
  it('exposes per-session Approval and Sandbox TTL controls inside Composer Tune', async () => {
    const onChangeSessionSecurity = vi.fn().mockResolvedValue(undefined);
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
        onChangeDeliveryMode={vi.fn().mockResolvedValue(undefined)}
        sessionApprovalMode="strict"
        sessionApprovalSource="project"
        sessionApprovalOverride=""
        sessionSandboxMode="enforce"
        sessionSandboxSource="config"
        sessionSandboxOverride=""
        onChangeSessionSecurity={onChangeSessionSecurity}
        onUploadAttachment={vi.fn()}
        onSubmit={vi.fn().mockResolvedValue(undefined)}
        onCancelTurn={vi.fn().mockResolvedValue(undefined)}
        onOpenRewind={vi.fn()}
        onToggleTalk={vi.fn()}
      />,
    );

    fireEvent.click(screen.getByRole('button', { name: /Tune/i }));
    expect(screen.getByRole('group', { name: /Approval mode for this chat/i })).toBeInTheDocument();
    expect(screen.getByRole('group', { name: /Sandbox mode for this chat/i })).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Bypass' }));
    expect(onChangeSessionSecurity).toHaveBeenCalledWith({ approval_mode: 'bypass' });

    fireEvent.click(screen.getByRole('button', { name: 'Admin 15m' }));
    expect(onChangeSessionSecurity).toHaveBeenCalledWith({ sandbox_mode: 'none', sandbox_ttl: '15m' });

    fireEvent.click(screen.getByRole('button', { name: 'Enforce' }));
    expect(onChangeSessionSecurity).toHaveBeenCalledWith({ sandbox_mode: 'enforce' });
  });

  it('supports time-boxed Admin Mode 15m enable and Lock Now in SecurityScreen', async () => {
    const futureExpiry = new Date(Date.now() + 15 * 60_000).toISOString();
    const opCalls: Array<{ path: string; body: unknown }> = [];
    const bridge = new MockRuntimeBridge((path, method, body) => {
      if (method === 'POST' && path === '/v1/app/operations/security.status') {
        return {
          operation_id: 'security.status',
          data: {
            approval_mode: 'auto_safe',
            approval_source: 'config',
            sandbox_mode: 'enforce',
            sandbox_source: 'config',
          },
        };
      }
      if (method === 'POST' && path === '/v1/app/operations/security.sandbox') {
        opCalls.push({ path, body });
        const input = ((body as { input?: Record<string, unknown> })?.input || {}) as Record<string, unknown>;
        if (input.mode === 'none') {
          return {
            operation_id: 'security.sandbox',
            data: {
              approval_mode: 'auto_safe',
              approval_source: 'config',
              sandbox_mode: 'none',
              sandbox_source: 'override',
              sandbox_expires_at: futureExpiry,
            },
          };
        }
        return {
          operation_id: 'security.sandbox',
          data: {
            approval_mode: 'auto_safe',
            approval_source: 'config',
            sandbox_mode: 'enforce',
            sandbox_source: 'override',
          },
        };
      }
      return {};
    });
    const client = new AuraWorkspaceClient(bridge);

    const doc: ConfigDocumentResponse = {
      active_revision: 1,
      global_revision: 1,
      node_local_revision: 1,
      config_mode: 'ui',
      safe_mode: false,
      pending_restart: false,
      pending_restart_fields: [],
      etag: '"v1"',
      config: { security: { approval_mode: 'auto_safe', sandbox_mode: 'enforce' } },
      provenance: {},
    };

    render(
      <SecurityScreen
        client={client}
        doc={doc}
        passkeys={[]}
        onApplyPatch={vi.fn().mockResolvedValue(true)}
        onRegisterPasskey={vi.fn().mockResolvedValue(undefined)}
      />,
    );

    await waitFor(() => expect(screen.getByTestId('runtime-admin-mode-card')).toBeInTheDocument());
    fireEvent.click(screen.getByRole('button', { name: 'Enable Admin (15m)' }));

    await waitFor(() => expect(screen.getByRole('button', { name: 'Lock Now' })).toBeInTheDocument());
    expect(opCalls[0]?.body).toEqual({ input: { mode: 'none', ttl: '15m' } });

    fireEvent.click(screen.getByRole('button', { name: 'Lock Now' }));
    await waitFor(() => expect(screen.getByText('Sandbox Enforced')).toBeInTheDocument());
    expect(opCalls[1]?.body).toEqual({ input: { mode: 'enforce' } });
  });

  it('edits and saves project default_approval_mode and default_sandbox_mode in ProjectsSettingsScreen', async () => {
    let savedPatch: Record<string, unknown> | undefined;
    const baseProj: ProjectView = {
      id: 'proj_ops',
      slug: 'ops',
      name: 'Ops Server',
      instructions: '',
      default_approval_mode: '',
      default_sandbox_mode: '',
      color: 'cobalt',
      icon: 'terminal',
      pinned: false,
      archived: false,
      host_kind: 'none',
      online: true,
      manifest_drift: false,
      folders: [],
      session_count: 0,
      created_at: '2026-12-21T00:00:00Z',
      updated_at: '2026-12-21T00:00:00Z',
    };
    const bridge = new MockRuntimeBridge((path, method, body) => {
      if (method === 'GET' && path.startsWith('/v1/app/projects')) {
        return { projects: [baseProj], general_session_count: 0 };
      }
      if (method === 'PATCH' && path === '/v1/app/projects/proj_ops') {
        const patch = body as Record<string, unknown>;
        savedPatch = patch;
        return {
          project: {
            ...baseProj,
            default_approval_mode: String(patch.default_approval_mode || ''),
            default_sandbox_mode: String(patch.default_sandbox_mode || ''),
          },
        };
      }
      return {};
    });
    const client = new AuraWorkspaceClient(bridge);

    render(
      <ProjectsSettingsScreen
        client={client}
        deviceId="dev_1"
        personas={[]}
        nodeTargets={[]}
        projects={[baseProj]}
        onProjectsChanged={vi.fn().mockResolvedValue(undefined)}
        onOpenNewProject={vi.fn()}
        onOpenPairNode={vi.fn()}
      />,
    );

    const approvalSelect = await screen.findByLabelText('Default Approval Mode');
    const sandboxSelect = await screen.findByLabelText('Default Sandbox Mode');
    fireEvent.change(approvalSelect, { target: { value: 'strict' } });
    fireEvent.change(sandboxSelect, { target: { value: 'none' } });
    fireEvent.click(screen.getByRole('button', { name: /Save Project/i }));

    await waitFor(() => expect(savedPatch).toBeDefined());
    expect(savedPatch?.default_approval_mode).toBe('strict');
    expect(savedPatch?.default_sandbox_mode).toBe('none');
  });
});
