import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { App } from '../App';
import { AuraWorkspaceClient } from '../api/client';
import type { NodeTarget, ProjectView, SessionListItem } from '../api/types';
import { AddProjectModal } from '../components/AddProjectModal';
import { OperationsHubScreen } from '../features/ops/OperationsHubScreen';
import { SettingsHub } from '../features/settings/SettingsHub';
import { CodingWorkbench } from '../features/workbench/CodingWorkbench';
import { MockRuntimeBridge } from './mockBridge';

function makeProjectsFixture(): ProjectView[] {
  return [
    {
      id: 'proj_aura',
      slug: 'aura',
      name: 'Aura',
      instructions: 'Go 1.26 modular monolith',
      default_persona_id: 'main',
      default_model_route: 'deep',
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
        {
          id: 'fld_docs',
          alias: 'docs',
          location: 'station',
          root_path: '/srv/obsidian/aura',
          read_only: true,
          is_primary: false,
          sandbox_posture: 'linux_landlock',
          online: true,
          manifest_drift: false,
          sort_order: 1,
          created_at: '2026-12-20T08:00:00Z',
          updated_at: '2026-12-20T08:00:00Z',
        },
      ],
      session_count: 1,
      last_session_at: '2026-12-20T09:00:00Z',
      created_at: '2026-12-20T08:00:00Z',
      updated_at: '2026-12-20T09:00:00Z',
    },
    {
      id: 'proj_finances',
      slug: 'finances',
      name: 'Finances',
      instructions: 'Monthly budget tracking',
      color: 'emerald',
      icon: 'book',
      pinned: false,
      archived: false,
      host_kind: 'none',
      online: true,
      manifest_drift: false,
      folders: [],
      session_count: 1,
      last_session_at: '2026-12-20T08:30:00Z',
      created_at: '2026-12-20T08:00:00Z',
      updated_at: '2026-12-20T08:30:00Z',
    },
  ];
}

function makeSessionsFixture(): SessionListItem[] {
  return [
    {
      id: 'main/app/sess_aura_1',
      agent_id: 'main',
      origin: 'app',
      title: 'Multi-Root Landlock',
      created_at: '2026-12-20T08:00:00Z',
      updated_at: '2026-12-20T09:00:00Z',
      delivery_mode: 'queue',
      project_id: 'proj_aura',
      project_slug: 'aura',
      project_name: 'Aura',
      project_host_kind: 'station',
      project_folder_count: 2,
    },
    {
      id: 'main/app/sess_fin_1',
      agent_id: 'main',
      origin: 'app',
      title: 'Q4 Cashflow',
      created_at: '2026-12-20T08:00:00Z',
      updated_at: '2026-12-20T08:30:00Z',
      delivery_mode: 'queue',
      project_id: 'proj_finances',
      project_slug: 'finances',
      project_name: 'Finances',
      project_host_kind: 'none',
      project_folder_count: 0,
    },
    {
      id: 'main/app/sess_gen_1',
      agent_id: 'main',
      origin: 'app',
      title: 'Daily Briefing',
      created_at: '2026-12-20T08:00:00Z',
      updated_at: '2026-12-20T08:15:00Z',
      delivery_mode: 'queue',
      project_id: null,
    },
  ];
}

function makeNodeFixture(): NodeTarget[] {
  return [
    {
      device_id: 'dev_mac_01',
      name: 'MacBook Pro',
      device_role: 'executor',
      os_platform: 'macos',
      online: true,
      remote_exec_enabled: true,
      panic_halted: false,
      sandbox_posture: 'host_os_core',
      workspaces: [
        {
          workspace_alias: 'mobile',
          label: 'Mobile App',
          root_path: '/Users/owner/aura/mobile',
          read_only: false,
          sandbox_posture: 'host_os_core',
          owner_enabled: true,
        },
      ],
    },
  ];
}

function createProjectsBridge(opts?: {
  mode?: 'web' | 'tauri';
  pickWorkspaceFolder?: () => Promise<string | null>;
}) {
  let projects = makeProjectsFixture();
  let sessions = makeSessionsFixture();
  const targets = makeNodeFixture();

  const bridge = new MockRuntimeBridge(
    (path, method, body) => {
      if (path === '/v1/app/web/me') {
        return {
          device_id: 'dev_web_1',
          owner_id: 'owner_1',
          device_name: 'Operator Desktop',
          platform: opts?.mode === 'tauri' ? 'desktop' : 'web',
          capabilities: ['chat', 'approvals', 'canvas', 'voice', 'config_admin'],
          csrf_token: 'csrf_tok',
        };
      }
      if (path === '/v1/app/personas') {
        return {
          default_agent_id: 'main',
          personas: [
            { id: 'main', name: 'Aura', is_default: true },
            { id: 'architect', name: 'Architect', is_default: false },
          ],
        };
      }
      if (path.startsWith('/v1/app/projects') && method === 'GET') {
        const includeArchived = path.includes('include_archived=1');
        return {
          projects: includeArchived ? projects : projects.filter((p) => !p.archived),
          general_session_count: sessions.filter((s) => !s.project_id).length,
        };
      }
      if (path === '/v1/app/projects/validate-path' && method === 'POST') {
        const req = body as { root_path: string };
        if (req.root_path === '/etc' || req.root_path.includes('.ssh')) {
          return {
            valid: false,
            is_git_repo: false,
            error_code: 'project_path_denied',
            reason: 'System or secret directories are not permitted',
          };
        }
        const seg = req.root_path.split('/').filter(Boolean).pop() || 'repo';
        return {
          valid: true,
          canonical_path: req.root_path,
          suggested_alias: seg,
          suggested_name: seg.charAt(0).toUpperCase() + seg.slice(1),
          suggested_slug: seg.toLowerCase(),
          is_git_repo: true,
          sandbox_posture: 'linux_landlock',
        };
      }
      if (path === '/v1/app/projects/station-grant-challenge' && method === 'POST') {
        const req = body as {
          action: string;
          project_id?: string;
          folder_id?: string;
          folders?: Array<{ root_path: string; read_only?: boolean }>;
        };
        const suffix = `${req.action}_${req.folders?.length || 0}_${req.folder_id || 'none'}`;
        const requestDigest = `req_${suffix}`.padEnd(64, 'a').slice(0, 64);
        const previewDigest = `pre_${suffix}`.padEnd(64, 'b').slice(0, 64);
        return {
          request_digest: requestDigest,
          preview_digest: previewDigest,
          unlock_challenge: {
            operation_id: 'projects.approve_station_folder',
            device_id: 'dev_web_1',
            nonce: 'c'.repeat(32),
            request_digest: requestDigest,
            preview_digest: previewDigest,
            expires_at: '2099-01-01T00:00:00Z',
          },
        };
      }
      if (path === '/v1/app/projects' && method === 'POST') {
        const req = body as {
          name: string;
          slug?: string;
          instructions?: string;
          color?: ProjectView['color'];
          icon?: ProjectView['icon'];
          pinned?: boolean;
          folders?: Array<{
            alias?: string;
            location: 'station' | 'node';
            root_path?: string;
            device_id?: string;
            workspace_alias?: string;
            read_only?: boolean;
            is_primary?: boolean;
          }>;
        };
        const folders = (req.folders || []).map((f, idx) => ({
          id: `fld_new_${idx}`,
          alias: f.alias || `folder_${idx}`,
          location: f.location,
          root_path: f.root_path,
          device_id: f.device_id,
          workspace_alias: f.workspace_alias,
          read_only: Boolean(f.read_only),
          is_primary: f.is_primary ?? idx === 0,
          sandbox_posture: (f.location === 'station' ? 'linux_landlock' : 'host_os_core') as
            | 'linux_landlock'
            | 'host_os_core',
          online: true,
          manifest_drift: false,
          sort_order: idx,
          created_at: '2026-12-20T10:00:00Z',
          updated_at: '2026-12-20T10:00:00Z',
        }));
        const created: ProjectView = {
          id: `proj_${req.name.toLowerCase().replace(/\s+/g, '_')}`,
          slug: req.slug || req.name.toLowerCase().replace(/\s+/g, '-'),
          name: req.name,
          instructions: req.instructions || '',
          color: req.color || 'cobalt',
          icon: req.icon || 'folder',
          pinned: Boolean(req.pinned),
          archived: false,
          host_kind: folders.length === 0 ? 'none' : folders[0].location,
          device_id: folders[0]?.device_id,
          device_name: folders[0]?.device_id === 'dev_mac_01' ? 'MacBook Pro' : undefined,
          online: true,
          manifest_drift: false,
          folders,
          session_count: 0,
          created_at: '2026-12-20T10:00:00Z',
          updated_at: '2026-12-20T10:00:00Z',
        };
        projects = [created, ...projects];
        return { project: created };
      }
      if (/^\/v1\/app\/projects\/[^/]+$/.test(path) && method === 'PATCH') {
        const pid = decodeURIComponent(path.split('/').pop() || '');
        const patch = body as Partial<ProjectView>;
        projects = projects.map((p) => (p.id === pid ? { ...p, ...patch } : p));
        return { project: projects.find((p) => p.id === pid) };
      }
      if (/^\/v1\/app\/projects\/[^/]+\/archive$/.test(path) && method === 'POST') {
        const pid = decodeURIComponent(path.split('/')[4] || '');
        const req = body as { archived: boolean };
        projects = projects.map((p) => (p.id === pid ? { ...p, archived: req.archived } : p));
        return { project: projects.find((p) => p.id === pid) };
      }
      if (/^\/v1\/app\/projects\/[^/]+$/.test(path) && method === 'DELETE') {
        const pid = decodeURIComponent(path.split('/').pop() || '');
        const detached = sessions.filter((s) => s.project_id === pid).length;
        projects = projects.filter((p) => p.id !== pid);
        sessions = sessions.map((s) => (s.project_id === pid ? { ...s, project_id: null } : s));
        return { deleted: true, detached_sessions: detached };
      }
      if (/^\/v1\/app\/projects\/[^/]+\/folders$/.test(path) && method === 'POST') {
        const pid = decodeURIComponent(path.split('/')[4] || '');
        const req = body as {
          alias?: string;
          location: 'station' | 'node';
          root_path?: string;
          device_id?: string;
          workspace_alias?: string;
          read_only?: boolean;
        };
        const newFolder = {
          id: `fld_added_${Date.now()}`,
          alias: req.alias || 'extra',
          location: req.location,
          root_path: req.root_path,
          device_id: req.device_id,
          workspace_alias: req.workspace_alias,
          read_only: Boolean(req.read_only),
          is_primary: false,
          sandbox_posture: 'linux_landlock' as const,
          online: true,
          manifest_drift: false,
          sort_order: 2,
          created_at: '2026-12-20T10:00:00Z',
          updated_at: '2026-12-20T10:00:00Z',
        };
        projects = projects.map((p) =>
          p.id === pid
            ? {
                ...p,
                host_kind: req.location,
                folders: [...p.folders, { ...newFolder, is_primary: p.folders.length === 0 }],
              }
            : p,
        );
        return { project: projects.find((p) => p.id === pid), folder: newFolder };
      }
      if (/^\/v1\/app\/projects\/[^/]+\/folders\/[^/]+$/.test(path) && method === 'PATCH') {
        const parts = path.split('/');
        const pid = decodeURIComponent(parts[4] || '');
        const fid = decodeURIComponent(parts[6] || '');
        const req = body as { alias?: string; read_only?: boolean; is_primary?: boolean; root_path?: string };
        projects = projects.map((p) => {
          if (p.id !== pid) return p;
          const nextFolders = p.folders.map((f) => {
            if (f.id === fid) {
              return {
                ...f,
                alias: req.alias ?? f.alias,
                read_only: req.read_only ?? f.read_only,
                is_primary: req.is_primary ?? f.is_primary,
                root_path: req.root_path ?? f.root_path,
              };
            }
            return req.is_primary ? { ...f, is_primary: false } : f;
          });
          return { ...p, folders: nextFolders };
        });
        const updatedProj = projects.find((p) => p.id === pid)!;
        return { project: updatedProj, folder: updatedProj.folders.find((f) => f.id === fid) };
      }
      if (/^\/v1\/app\/projects\/[^/]+\/folders\/[^/]+$/.test(path) && method === 'DELETE') {
        const parts = path.split('/');
        const pid = decodeURIComponent(parts[4] || '');
        const fid = decodeURIComponent(parts[6] || '');
        projects = projects.map((p) => {
          if (p.id !== pid) return p;
          const remaining = p.folders.filter((f) => f.id !== fid);
          if (remaining.length > 0 && !remaining.some((f) => f.is_primary)) {
            remaining[0] = { ...remaining[0], is_primary: true };
          }
          return {
            ...p,
            host_kind: remaining.length === 0 ? 'none' : p.host_kind,
            folders: remaining,
          };
        });
        return { project: projects.find((p) => p.id === pid) };
      }
      if (path === '/v1/app/sessions' && method === 'POST') {
        const req = body as { project_id?: string; agent_id?: string };
        const proj = projects.find((p) => p.id === req.project_id);
        const created: SessionListItem = {
          id: `main/app/created_${Date.now()}`,
          agent_id: req.agent_id || 'main',
          origin: 'app',
          title: proj ? `${proj.name} Chat` : 'General Chat',
          created_at: '2026-12-20T10:00:00Z',
          updated_at: '2026-12-20T10:00:00Z',
          delivery_mode: 'queue',
          project_id: req.project_id || null,
          project_slug: proj?.slug,
          project_name: proj?.name,
          project_host_kind: proj?.host_kind,
          project_folder_count: proj?.folders.length,
        };
        sessions = [created, ...sessions];
        return { session: created };
      }
      if (path.startsWith('/v1/app/sessions') && method === 'GET' && !path.includes('/events')) {
        return { sessions: [...sessions], has_more: false };
      }
      if (path.startsWith('/v1/app/sessions/') && method === 'PATCH' && !path.endsWith('/title') && !path.endsWith('/mode')) {
        const sid = decodeURIComponent(path.replace('/v1/app/sessions/', ''));
        const req = body as { project_id: string | null };
        const proj = projects.find((p) => p.id === req.project_id);
        sessions = sessions.map((s) =>
          s.id === sid
            ? {
                ...s,
                project_id: req.project_id,
                project_slug: proj?.slug,
                project_name: proj?.name,
                project_host_kind: proj?.host_kind,
                project_folder_count: proj?.folders.length,
              }
            : s,
        );
        return { session_id: sid, project_id: req.project_id };
      }
      if (path.includes('/events')) {
        return { session_id: sessions[0]?.id || '', events: [], has_more_before: false, oldest_seq: 0, latest_seq: 0 };
      }
      if (path === '/v1/app/commands') return { commands: [], groups: [] };
      if (path === '/v1/app/approvals') return { approvals: [] };
      if (path === '/v1/app/clarifications') return { clarifications: [] };
      if (path === '/v1/app/canvas/panels') return { panels: [] };
      if (path === '/v1/app/node/targets') return { targets };
      if (path.startsWith('/v1/app/workspace/tree')) {
        if (path.includes('folder=docs')) {
          return {
            root_label: 'docs',
            path: '',
            entries: [{ name: 'architecture.md', path: 'architecture.md', kind: 'file', size_bytes: 512 }],
            truncated: false,
          };
        }
        return {
          root_label: 'code',
          path: '',
          entries: [{ name: 'go.mod', path: 'go.mod', kind: 'file', size_bytes: 120 }],
          truncated: false,
        };
      }
      if (path.startsWith('/v1/app/workspace/file')) {
        return {
          path: path.includes('architecture.md') ? 'architecture.md' : 'go.mod',
          content: path.includes('architecture.md') ? '# Aura Architecture' : 'module aura',
          size_bytes: 19,
          redacted: true,
        };
      }
      if (path.startsWith('/v1/app/workspace/diff')) {
        return {
          diff: path.includes('folder=docs') ? '@@ -1 +1 @@\n-old doc\n+new doc' : '@@ -1 +1 @@\n-old code\n+new code',
          redacted: true,
        };
      }
      if (path.startsWith('/v1/app/workspace/checkpoints')) {
        return {
          checkpoints: [
            {
              id: 'cp_code_1',
              kind: 'pre_turn',
              folder_alias: 'code',
              label: 'Before code edit',
              created_at: '2026-12-20T09:00:00Z',
            },
          ],
        };
      }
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
      if (path === '/v1/app/config/schema') return { properties: {} };
      if (path === '/v1/app/secrets') return { secrets: [] };
      if (path.startsWith('/v1/app/config/revisions')) return { revisions: [] };
      if (path === '/v1/app/webauthn/credentials') return { credentials: [] };
      return {};
    },
    opts,
  );

  return bridge;
}

describe('Multi-Project Workspaces, Grouped Sidebar, Multi-Root Workbench & Canonical Terminology', () => {
  it('supports sidebar All | By Project grouping, filter chips, + New Chat in Project, Move to Project, topbar switcher, and live project.changed WS updates', async () => {
    window.history.replaceState({}, '', '/');
    window.localStorage.clear();
    const bridge = createProjectsBridge();
    const client = new AuraWorkspaceClient(bridge);

    render(<App initialClient={client} />);
    await waitFor(() => expect(screen.getByTestId('chat-workspace')).toBeInTheDocument());

    expect(screen.getByTestId('project-group-proj_aura')).toBeInTheDocument();
    expect(screen.getByTestId('project-group-proj_finances')).toBeInTheDocument();
    expect(screen.getByTestId('project-group-general')).toBeInTheDocument();

    expect(screen.getByTestId('active-project-pill')).toHaveTextContent('Aura');
    expect(screen.getByTestId('active-project-pill')).toHaveTextContent('2 folders');

    fireEvent.click(screen.getByTestId('project-chip-proj_finances'));
    expect(screen.getByTestId('session-item-main/app/sess_fin_1')).toBeInTheDocument();
    expect(screen.queryByTestId('session-item-main/app/sess_aura_1')).not.toBeInTheDocument();

    fireEvent.click(screen.getByTestId('project-chip-all'));
    fireEvent.click(screen.getByRole('button', { name: 'All', pressed: false }));
    expect(screen.queryByTestId('project-group-proj_aura')).not.toBeInTheDocument();
    expect(screen.getByTestId('session-item-main/app/sess_aura_1')).toBeInTheDocument();
    expect(screen.getByTestId('session-item-main/app/sess_gen_1')).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'By Project' }));
    expect(screen.getByTestId('project-group-proj_aura')).toBeInTheDocument();

    fireEvent.click(screen.getByTestId('new-chat-in-project-proj_finances'));
    await waitFor(() => {
      const createCall = bridge.calls.find((c) => c.path === '/v1/app/sessions' && c.method === 'POST');
      expect(createCall?.body).toMatchObject({ project_id: 'proj_finances' });
    });
    await waitFor(() => {
      expect(screen.getByTestId('active-project-pill')).toHaveTextContent('Finances');
    });

    fireEvent.click(screen.getByTestId('move-session-btn-main/app/sess_gen_1'));
    expect(screen.getByTestId('move-session-modal')).toBeInTheDocument();
    fireEvent.click(screen.getByTestId('move-target-proj_aura'));

    await waitFor(() => {
      const patchCall = bridge.calls.find(
        (c) => c.method === 'PATCH' && c.path === `/v1/app/sessions/${encodeURIComponent('main/app/sess_gen_1')}`,
      );
      expect(patchCall?.body).toEqual({ project_id: 'proj_aura' });
    });

    act(() => {
      bridge.emitFrame({
        ws_seq: 55,
        hub_epoch: 'ep1',
        stream: 'system',
        type: 'project.changed',
        payload: {
          action: 'deleted',
          project_id: 'proj_finances',
        },
      });
    });

    await waitFor(() => expect(screen.queryByTestId('project-group-proj_finances')).not.toBeInTheDocument());
    expect(screen.getByTestId('active-project-pill')).toHaveTextContent('General');
  });

  it('creates 0-folder projects instantly without PasskeyModal and requires PasskeyModal + native picker for Station multi-folder projects', async () => {
    const pickWorkspaceFolder = vi.fn(async () => '/srv/repos/core');
    const bridge = createProjectsBridge({ mode: 'tauri', pickWorkspaceFolder });
    const client = new AuraWorkspaceClient(bridge);
    const onCreated = vi.fn();

    const { rerender } = render(
      <AddProjectModal
        open
        client={client}
        deviceId="dev_web_1"
        personas={[{ id: 'main', name: 'Aura', is_default: true }]}
        nodeTargets={makeNodeFixture()}
        onCreated={onCreated}
        onClose={vi.fn()}
      />,
    );

    fireEvent.change(screen.getByLabelText('Project Name'), { target: { value: 'Research Notes' } });
    fireEvent.change(screen.getByLabelText(/Project Instructions/i), {
      target: { value: 'Summarize papers concisely.' },
    });
    fireEvent.click(screen.getByTestId('submit-create-project-btn'));

    await waitFor(() => expect(onCreated).toHaveBeenCalledTimes(1));
    expect(screen.queryByTestId('trusted-passkey-modal')).not.toBeInTheDocument();
    const zeroFolderCall = bridge.calls.find((c) => c.path === '/v1/app/projects' && c.method === 'POST');
    expect(zeroFolderCall?.body).toMatchObject({
      name: 'Research Notes',
      instructions: 'Summarize papers concisely.',
    });
    expect((zeroFolderCall?.body as Record<string, unknown>).unlock_proof).toBeUndefined();

    rerender(
      <AddProjectModal
        open={false}
        client={client}
        deviceId="dev_web_1"
        personas={[{ id: 'main', name: 'Aura', is_default: true }]}
        nodeTargets={makeNodeFixture()}
        onCreated={onCreated}
        onClose={vi.fn()}
      />,
    );
    rerender(
      <AddProjectModal
        open
        client={client}
        deviceId="dev_web_1"
        personas={[{ id: 'main', name: 'Aura', is_default: true }]}
        nodeTargets={makeNodeFixture()}
        onCreated={onCreated}
        onClose={vi.fn()}
      />,
    );

    fireEvent.change(screen.getByTestId('station-folder-path-input'), { target: { value: '/etc' } });
    fireEvent.click(screen.getByTestId('validate-station-path-btn'));
    await waitFor(() =>
      expect(screen.getByTestId('station-path-validation-result')).toHaveTextContent('project_path_denied'),
    );

    fireEvent.click(screen.getByTestId('browse-station-folder-btn'));
    await waitFor(() => expect(pickWorkspaceFolder).toHaveBeenCalledTimes(1));
    await waitFor(() =>
      expect(screen.getByTestId('station-path-validation-result')).toHaveTextContent('/srv/repos/core'),
    );
    fireEvent.click(screen.getByTestId('add-draft-station-folder-btn'));
    expect(screen.getByTestId('draft-folders-list')).toHaveTextContent('/srv/repos/core');

    fireEvent.click(screen.getByTestId('submit-create-project-btn'));
    await waitFor(() => expect(screen.getByTestId('trusted-passkey-modal')).toBeInTheDocument());

    const singleGrantCall = bridge.calls
      .filter((c) => c.path === '/v1/app/projects/station-grant-challenge' && c.method === 'POST')
      .pop();
    expect(singleGrantCall?.body).toEqual({
      action: 'create_project',
      folders: [{ root_path: '/srv/repos/core', read_only: false }],
    });

    const confirmButtons = screen.getAllByRole('button', { name: /Verify & Create Project/i });
    fireEvent.click(confirmButtons[confirmButtons.length - 1]);

    await waitFor(() => expect(onCreated).toHaveBeenCalledTimes(2));
    const expectedSingleReq = 'req_create_project_1_none'.padEnd(64, 'a').slice(0, 64);
    const expectedSinglePre = 'pre_create_project_1_none'.padEnd(64, 'b').slice(0, 64);
    const createCalls = bridge.calls.filter((c) => c.path === '/v1/app/projects' && c.method === 'POST');
    const stationCall = createCalls[createCalls.length - 1];
    expect(stationCall.body).toMatchObject({
      folders: [
        expect.objectContaining({
          location: 'station',
          root_path: '/srv/repos/core',
          alias: 'core',
        }),
      ],
      request_digest: expectedSingleReq,
      preview_digest: expectedSinglePre,
      unlock_proof: expect.objectContaining({ signature_b64: 'c2lnbmF0dXJl' }),
    });

    rerender(
      <AddProjectModal
        open={false}
        client={client}
        deviceId="dev_web_1"
        personas={[{ id: 'main', name: 'Aura', is_default: true }]}
        nodeTargets={makeNodeFixture()}
        onCreated={onCreated}
        onClose={vi.fn()}
      />,
    );
    rerender(
      <AddProjectModal
        open
        client={client}
        deviceId="dev_web_1"
        personas={[{ id: 'main', name: 'Aura', is_default: true }]}
        nodeTargets={makeNodeFixture()}
        onCreated={onCreated}
        onClose={vi.fn()}
      />,
    );

    fireEvent.change(screen.getByTestId('station-folder-path-input'), { target: { value: '/srv/repos/app' } });
    fireEvent.click(screen.getByTestId('validate-station-path-btn'));
    await waitFor(() =>
      expect(screen.getByTestId('station-path-validation-result')).toHaveTextContent('/srv/repos/app'),
    );
    fireEvent.click(screen.getByTestId('add-draft-station-folder-btn'));

    fireEvent.change(screen.getByTestId('station-folder-path-input'), { target: { value: '/srv/obsidian/notes' } });
    fireEvent.click(screen.getByTestId('validate-station-path-btn'));
    await waitFor(() =>
      expect(screen.getByTestId('station-path-validation-result')).toHaveTextContent('/srv/obsidian/notes'),
    );
    fireEvent.click(screen.getByLabelText('Folder read-only'));
    fireEvent.click(screen.getByTestId('add-draft-station-folder-btn'));

    fireEvent.click(screen.getByTestId('submit-create-project-btn'));
    await waitFor(() => expect(screen.getByTestId('trusted-passkey-modal')).toBeInTheDocument());

    const multiGrantCall = bridge.calls
      .filter((c) => c.path === '/v1/app/projects/station-grant-challenge' && c.method === 'POST')
      .pop();
    expect(multiGrantCall?.body).toEqual({
      action: 'create_project',
      folders: [
        { root_path: '/srv/repos/app', read_only: false },
        { root_path: '/srv/obsidian/notes', read_only: true },
      ],
    });

    const multiConfirmButtons = screen.getAllByRole('button', { name: /Verify & Create Project/i });
    fireEvent.click(multiConfirmButtons[multiConfirmButtons.length - 1]);
    await waitFor(() => expect(onCreated).toHaveBeenCalledTimes(3));

    const expectedMultiReq = 'req_create_project_2_none'.padEnd(64, 'a').slice(0, 64);
    const expectedMultiPre = 'pre_create_project_2_none'.padEnd(64, 'b').slice(0, 64);
    const allCreateCalls = bridge.calls.filter((c) => c.path === '/v1/app/projects' && c.method === 'POST');
    expect(allCreateCalls[allCreateCalls.length - 1].body).toMatchObject({
      request_digest: expectedMultiReq,
      preview_digest: expectedMultiPre,
      unlock_proof: expect.objectContaining({ signature_b64: 'c2lnbmF0dXJl' }),
    });
    expect(bridge.calls.some((c) => c.path.includes('/v1/app/operations/projects.approve_station_folder'))).toBe(false);
  });

  it('renders multi-root CodingWorkbench per-folder tree, Diff & Checkpoints selectors, and clean empty state for 0-folder projects', async () => {
    const bridge = createProjectsBridge();
    const client = new AuraWorkspaceClient(bridge);
    const [multiRootProject, zeroFolderProject] = makeProjectsFixture();

    const { rerender } = render(
      <CodingWorkbench
        client={client}
        sessionId="main/app/sess_aura_1"
        activeProject={multiRootProject}
        toolLogs={[]}
        onConfirmRewind={vi.fn(async () => undefined)}
      />,
    );

    expect(screen.getByTestId('workbench-folder-root-code')).toHaveTextContent('RW');
    expect(screen.getByTestId('workbench-folder-root-docs')).toHaveTextContent('RO');
    await waitFor(() => expect(screen.getByText('go.mod')).toBeInTheDocument());

    fireEvent.click(
      within(screen.getByTestId('workbench-folder-root-docs')).getByRole('button', { expanded: false }),
    );
    await waitFor(() => expect(screen.getByText('architecture.md')).toBeInTheDocument());
    expect(
      bridge.calls.some(
        (c) => c.path.includes('/v1/app/workspace/tree') && c.path.includes('project_id=proj_aura') && c.path.includes('folder=docs'),
      ),
    ).toBe(true);

    fireEvent.click(screen.getByText('architecture.md'));
    await waitFor(() => expect(screen.getByTestId('workbench-markdown-preview')).toHaveTextContent('Aura Architecture'));
    fireEvent.click(screen.getByRole('button', { name: 'Raw' }));
    await waitFor(() => expect(screen.getByTestId('workbench-raw-viewer')).toHaveTextContent('# Aura Architecture'));

    fireEvent.click(screen.getByRole('tab', { name: 'Diff' }));
    await waitFor(() => expect(screen.getByText('+new code')).toBeInTheDocument());
    fireEvent.change(screen.getByTestId('workbench-diff-folder-select'), { target: { value: 'docs' } });
    await waitFor(() => expect(screen.getByText('+new doc')).toBeInTheDocument());

    fireEvent.click(screen.getByRole('tab', { name: 'Checkpoints' }));
    await waitFor(() => expect(screen.getByTestId('checkpoint-cp_code_1')).toBeInTheDocument());
    fireEvent.change(screen.getByTestId('workbench-checkpoints-folder-select'), { target: { value: 'docs' } });
    await waitFor(() =>
      expect(
        bridge.calls.some(
          (c) =>
            c.path.includes('/v1/app/workspace/checkpoints') &&
            c.path.includes('project_id=proj_aura') &&
            c.path.includes('folder=docs'),
        ),
      ).toBe(true),
    );

    const onAttachFolder = vi.fn();
    rerender(
      <CodingWorkbench
        client={client}
        sessionId="main/app/sess_fin_1"
        activeProject={zeroFolderProject}
        toolLogs={[]}
        onConfirmRewind={vi.fn(async () => undefined)}
        onAttachFolder={onAttachFolder}
      />,
    );
    expect(screen.getByTestId('workbench-empty-state')).toHaveTextContent('Finances has no attached folders');
    fireEvent.click(screen.getByTestId('workbench-attach-folder-cta'));
    expect(onAttachFolder).toHaveBeenCalledTimes(1);
  });

  it('manages projects and multi-root folders in /settings/projects with scoped Passkey only on Station widening and detach-sessions delete warning', async () => {
    const bridge = createProjectsBridge();
    const client = new AuraWorkspaceClient(bridge);
    const projects = makeProjectsFixture();

    render(
      <SettingsHub
        client={client}
        initialSection="projects"
        deviceId="dev_web_1"
        personas={[{ id: 'main', name: 'Aura', is_default: true }]}
        nodeTargets={makeNodeFixture()}
        projects={projects}
      />,
    );

    await waitFor(() => expect(screen.getByTestId('settings-projects-screen')).toBeInTheDocument());

    fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'Aura Core' } });
    fireEvent.click(screen.getByTestId('save-project-meta-btn'));
    await waitFor(() =>
      expect(bridge.calls.some((c) => c.path === '/v1/app/projects/proj_aura' && c.method === 'PATCH')).toBe(true),
    );
    expect(screen.queryByTestId('trusted-passkey-modal')).not.toBeInTheDocument();

    fireEvent.click(screen.getByTestId('toggle-ro-folder-fld_code'));
    await waitFor(() =>
      expect(
        bridge.calls.some(
          (c) =>
            c.path === '/v1/app/projects/proj_aura/folders/fld_code' &&
            c.method === 'PATCH' &&
            (c.body as { read_only?: boolean }).read_only === true,
        ),
      ).toBe(true),
    );
    expect(screen.queryByTestId('trusted-passkey-modal')).not.toBeInTheDocument();

    fireEvent.click(screen.getByTestId('toggle-ro-folder-fld_docs'));
    await waitFor(() => expect(screen.getByTestId('trusted-passkey-modal')).toBeInTheDocument());

    const widenGrantCall = bridge.calls
      .filter((c) => c.path === '/v1/app/projects/station-grant-challenge' && c.method === 'POST')
      .pop();
    expect(widenGrantCall?.body).toEqual({
      action: 'update_folder',
      project_id: 'proj_aura',
      folder_id: 'fld_docs',
      folders: [{ root_path: '/srv/obsidian/aura', read_only: false }],
    });

    fireEvent.click(screen.getByRole('button', { name: 'Verify & Enable Write Access' }));

    const expectedWidenReq = 'req_update_folder_1_fld_docs'.padEnd(64, 'a').slice(0, 64);
    const expectedWidenPre = 'pre_update_folder_1_fld_docs'.padEnd(64, 'b').slice(0, 64);
    await waitFor(() =>
      expect(
        bridge.calls.some(
          (c) =>
            c.path === '/v1/app/projects/proj_aura/folders/fld_docs' &&
            c.method === 'PATCH' &&
            (c.body as { read_only?: boolean; request_digest?: string; preview_digest?: string; unlock_proof?: unknown })
              .read_only === false &&
            (c.body as { request_digest?: string }).request_digest === expectedWidenReq &&
            (c.body as { preview_digest?: string }).preview_digest === expectedWidenPre &&
            Boolean((c.body as { unlock_proof?: unknown }).unlock_proof),
        ),
      ).toBe(true),
    );

    fireEvent.change(screen.getByLabelText('Add Station folder path'), { target: { value: '/srv/repos/extra' } });
    fireEvent.click(screen.getByRole('button', { name: 'Validate Path' }));
    await waitFor(() => expect(screen.getByTestId('confirm-add-station-folder-btn')).toBeInTheDocument());
    fireEvent.click(screen.getByTestId('confirm-add-station-folder-btn'));
    await waitFor(() => expect(screen.getByTestId('trusted-passkey-modal')).toBeInTheDocument());

    const addGrantCall = bridge.calls
      .filter((c) => c.path === '/v1/app/projects/station-grant-challenge' && c.method === 'POST')
      .pop();
    expect(addGrantCall?.body).toEqual({
      action: 'add_folder',
      project_id: 'proj_aura',
      folders: [{ root_path: '/srv/repos/extra', read_only: false }],
    });

    const addConfirmButtons = screen.getAllByRole('button', { name: 'Verify & Attach Folder' });
    fireEvent.click(addConfirmButtons[addConfirmButtons.length - 1]);

    const expectedAddReq = 'req_add_folder_1_none'.padEnd(64, 'a').slice(0, 64);
    const expectedAddPre = 'pre_add_folder_1_none'.padEnd(64, 'b').slice(0, 64);
    await waitFor(() =>
      expect(
        bridge.calls.some(
          (c) =>
            c.path === '/v1/app/projects/proj_aura/folders' &&
            c.method === 'POST' &&
            (c.body as { root_path?: string }).root_path === '/srv/repos/extra' &&
            (c.body as { request_digest?: string }).request_digest === expectedAddReq &&
            (c.body as { preview_digest?: string }).preview_digest === expectedAddPre &&
            Boolean((c.body as { unlock_proof?: unknown }).unlock_proof),
        ),
      ).toBe(true),
    );
    expect(bridge.calls.some((c) => c.path.includes('/v1/app/operations/projects.approve_station_folder'))).toBe(false);

    fireEvent.click(screen.getByTestId('delete-project-btn'));
    expect(screen.getByTestId('delete-project-confirm')).toHaveTextContent('detach its 1 linked session(s) to General');
    fireEvent.click(screen.getByTestId('confirm-delete-project-btn'));
    await waitFor(() =>
      expect(bridge.calls.some((c) => c.path === '/v1/app/projects/proj_aura' && c.method === 'DELETE')).toBe(true),
    );
  });

  it('uses canonical Folders / Shared Folders terminology on Remote Node screens', async () => {
    const bridge = createProjectsBridge();
    const client = new AuraWorkspaceClient(bridge);

    const { unmount } = render(
      <SettingsHub client={client} initialSection="nodes" nodeTargets={makeNodeFixture()} />,
    );
    await waitFor(() => expect(screen.getByTestId('settings-nodes-screen')).toBeInTheDocument());
    expect(screen.getByText('Shared Folder')).toBeInTheDocument();
    unmount();

    render(
      <OperationsHubScreen
        client={client}
        me={{
          device_id: 'dev_web_1',
          owner_id: 'owner_1',
          device_name: 'Operator',
          platform: 'web',
          capabilities: ['chat', 'approvals'],
        }}
        initialTab="nodes"
        approvals={[]}
        clarifications={[]}
        nodeTargets={makeNodeFixture()}
        activeSessionId="main/app/s1"
        onResolveApproval={vi.fn(async () => undefined)}
        onAnswerClarification={vi.fn(async () => undefined)}
        onDesktopPanic={vi.fn(async () => undefined)}
      />,
    );
    await waitFor(() => expect(screen.getByTestId('ops-nodes-tab')).toBeInTheDocument());
    expect(screen.getByText(/Folders: mobile/)).toBeInTheDocument();
    expect(screen.queryByText(/Workspaces: mobile/)).not.toBeInTheDocument();
  });

  it('preserves in-progress form edits in AddProjectModal and ProjectsSettingsScreen when live WS updates produce new prop references', async () => {
    const bridge = createProjectsBridge();
    const client = new AuraWorkspaceClient(bridge);
    const initialNodes = makeNodeFixture();

    const { rerender, unmount } = render(
      <AddProjectModal
        open
        client={client}
        deviceId="dev_web_1"
        personas={[{ id: 'main', name: 'Aura', is_default: true }]}
        nodeTargets={initialNodes}
        onCreated={vi.fn()}
        onClose={vi.fn()}
      />,
    );

    fireEvent.change(screen.getByLabelText('Project Name'), { target: { value: 'Unsaved Draft' } });
    fireEvent.change(screen.getByLabelText(/Project Instructions/i), {
      target: { value: 'Keep this instruction intact' },
    });
    fireEvent.change(screen.getByTestId('station-folder-path-input'), {
      target: { value: '/srv/repos/draft' },
    });

    const refreshedNodes: NodeTarget[] = initialNodes.map((n) => ({ ...n, online: !n.online }));
    rerender(
      <AddProjectModal
        open
        client={client}
        deviceId="dev_web_1"
        personas={[{ id: 'main', name: 'Aura', is_default: true }]}
        nodeTargets={refreshedNodes}
        onCreated={vi.fn()}
        onClose={vi.fn()}
      />,
    );

    expect(screen.getByLabelText('Project Name')).toHaveValue('Unsaved Draft');
    expect(screen.getByLabelText(/Project Instructions/i)).toHaveValue('Keep this instruction intact');
    expect(screen.getByTestId('station-folder-path-input')).toHaveValue('/srv/repos/draft');
    unmount();

    const initialProjects = makeProjectsFixture();
    const settingsRender = render(
      <SettingsHub
        client={client}
        initialSection="projects"
        deviceId="dev_web_1"
        personas={[{ id: 'main', name: 'Aura', is_default: true }]}
        nodeTargets={initialNodes}
        projects={initialProjects}
      />,
    );

    await waitFor(() => expect(screen.getByTestId('settings-projects-screen')).toBeInTheDocument());
    fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'Edited In Progress' } });
    fireEvent.change(screen.getByLabelText(/Project Instructions/i), {
      target: { value: 'Do not wipe on heartbeat' },
    });
    fireEvent.change(screen.getByLabelText('Add Station folder path'), {
      target: { value: '/srv/repos/new-root' },
    });

    const refreshedProjects = initialProjects.map((p) => ({
      ...p,
      online: !p.online,
      session_count: p.session_count + 1,
    }));
    settingsRender.rerender(
      <SettingsHub
        client={client}
        initialSection="projects"
        deviceId="dev_web_1"
        personas={[{ id: 'main', name: 'Aura', is_default: true }]}
        nodeTargets={refreshedNodes}
        projects={refreshedProjects}
      />,
    );

    expect(screen.getByLabelText('Name')).toHaveValue('Edited In Progress');
    expect(screen.getByLabelText(/Project Instructions/i)).toHaveValue('Do not wipe on heartbeat');
    expect(screen.getByLabelText('Add Station folder path')).toHaveValue('/srv/repos/new-root');
  });

  it('displays checkpoints from all project folders with folder_alias badges and resolves alias from folder_id fallback', async () => {
    const bridge = createProjectsBridge();
    const origRequest = bridge.request.bind(bridge);
    vi.spyOn(bridge, 'request').mockImplementation(async <T,>(path: string, init?: Parameters<typeof origRequest>[1]): Promise<T> => {
      if (path.startsWith('/v1/app/workspace/checkpoints')) {
        const allCheckpoints = [
          {
            id: 'cp_code_all',
            kind: 'pre_turn',
            project_id: 'proj_aura',
            folder_id: 'fld_code',
            folder_alias: 'code',
            label: 'Primary code checkpoint',
            created_at: '2026-12-21T09:00:00Z',
          },
          {
            id: 'cp_docs_all',
            kind: 'pre_turn',
            project_id: 'proj_aura',
            folder_id: 'fld_docs',
            label: 'Secondary docs checkpoint',
            created_at: '2026-12-21T09:05:00Z',
          },
        ];
        const filtered = path.includes('folder=docs')
          ? allCheckpoints.filter((c) => c.folder_id === 'fld_docs')
          : allCheckpoints;
        return { checkpoints: filtered } as T;
      }
      return origRequest<T>(path, init);
    });
    const client = new AuraWorkspaceClient(bridge);
    const [multiRootProject] = makeProjectsFixture();

    render(
      <CodingWorkbench
        client={client}
        sessionId="main/app/sess_aura_all"
        activeProject={multiRootProject}
        initialTab="checkpoints"
        toolLogs={[]}
        onConfirmRewind={vi.fn(async () => undefined)}
      />,
    );

    await waitFor(() => expect(screen.getByTestId('checkpoint-cp_code_all')).toBeInTheDocument());
    expect(screen.getByTestId('checkpoint-cp_docs_all')).toBeInTheDocument();
    expect(screen.getByTestId('checkpoint-cp_code_all')).toHaveTextContent('code');
    expect(screen.getByTestId('checkpoint-cp_docs_all')).toHaveTextContent('docs');
  });

  it('keeps selected project bound across turn 1 and turn 2 on an unsent new chat', async () => {
    const serverSessions: SessionListItem[] = [];
    const sentBodies: Array<{ path: string; body: Record<string, unknown> }> = [];
    const bridge = createProjectsBridge();
    const origRequest = bridge.request.bind(bridge);
    vi.spyOn(bridge, 'request').mockImplementation(async <T,>(path: string, init?: Parameters<typeof origRequest>[1]): Promise<T> => {
      if (path.startsWith('/v1/app/sessions?')) {
        return { sessions: serverSessions } as T;
      }
      if (init?.method === 'POST' && path.includes('/messages')) {
        const parsedBody =
          typeof init.body === 'string'
            ? (JSON.parse(init.body) as Record<string, unknown>)
            : {};
        sentBodies.push({ path, body: parsedBody });
        const encodedSid = path.replace('/v1/app/sessions/', '').replace('/messages', '');
        const sid = decodeURIComponent(encodedSid);
        const projectId = typeof parsedBody.project_id === 'string' ? parsedBody.project_id : null;
        if (!serverSessions.some((s) => s.id === sid)) {
          serverSessions.unshift({
            id: sid,
            agent_id: 'main',
            origin: 'app',
            delivery_mode: 'steer',
            title: 'Unsent project chat',
            project_id: projectId,
            project_slug: projectId ? 'aura' : undefined,
            project_name: projectId ? 'Aura' : undefined,
            project_host_kind: projectId ? 'station' : undefined,
            project_folder_count: projectId ? 2 : 0,
            created_at: '2026-12-21T10:00:00Z',
            updated_at: '2026-12-21T10:00:00Z',
          });
        }
        return { kind: 'turn', turn_id: `turn_${sentBodies.length}`, session_id: sid, state: 'accepted' } as T;
      }
      return origRequest<T>(path, init);
    });

    render(<App initialClient={new AuraWorkspaceClient(bridge)} />);
    await waitFor(() => expect(screen.getByTestId('active-project-pill')).toBeInTheDocument());

    fireEvent.click(screen.getByTestId('active-project-pill'));
    const popover = await screen.findByTestId('project-switcher-popover');
    fireEvent.click(within(popover).getByRole('menuitemradio', { name: /Aura/i }));
    expect(screen.getByTestId('active-project-pill')).toHaveTextContent('Aura');

    const composer = screen.getByRole('textbox', { name: /message/i });
    fireEvent.change(composer, { target: { value: 'Turn 1 message' } });
    fireEvent.click(screen.getByLabelText('Send message'));

    await waitFor(() => expect(sentBodies.length).toBe(1));
    expect(sentBodies[0].body).toMatchObject({ project_id: 'proj_aura' });
    await waitFor(() => expect(screen.getByTestId('active-project-pill')).toHaveTextContent('Aura'));
    await waitFor(() => expect(composer).toHaveValue(''));

    fireEvent.change(composer, { target: { value: 'Turn 2 message' } });
    fireEvent.click(screen.getByLabelText('Send message'));

    await waitFor(() => expect(sentBodies.length).toBe(2));
    expect(sentBodies[1].body).toMatchObject({ project_id: 'proj_aura' });
  });
});
