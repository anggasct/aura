import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { App } from '../App';
import { AuraWorkspaceClient } from '../api/client';
import type { ApprovalCard, NodeTarget, ProjectView } from '../api/types';
import { TrustedApprovalOverlay } from '../components/TrustedApprovalOverlay';
import { SettingsHub } from '../features/settings/SettingsHub';
import { AuraApiError } from '../platform/bridge';
import { encodeQrMatrix } from '../platform/qrcode';
import { MockRuntimeBridge } from './mockBridge';

function makeSampleTargets(): NodeTarget[] {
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
          workspace_alias: 'aura',
          label: 'Aura Repo',
          root_path: '/Users/owner/aura',
          read_only: false,
          sandbox_posture: 'host_os_core',
          owner_enabled: true,
        },
        {
          workspace_alias: 'docs',
          label: 'Docs',
          root_path: '/Users/owner/docs',
          read_only: true,
          sandbox_posture: 'host_os_core',
          owner_enabled: true,
        },
      ],
    },
    {
      device_id: 'dev_linux_02',
      name: 'Linux Workstation',
      device_role: 'standalone',
      os_platform: 'linux',
      online: true,
      remote_exec_enabled: true,
      panic_halted: false,
      sandbox_posture: 'linux_landlock',
      mesh_node_id: 'mesh-linux-02',
      mesh_status: 'standby · synced',
      workspaces: [
        {
          workspace_alias: 'infra',
          label: 'Infra',
          root_path: '/srv/infra',
          read_only: false,
          sandbox_posture: 'linux_landlock',
          owner_enabled: true,
        },
      ],
    },
  ];
}

function makeSampleNodeProjects(): ProjectView[] {
  return [
    {
      id: 'proj_mac_aura',
      slug: 'mac-aura',
      name: 'Mac Aura',
      instructions: 'Work on MacBook Pro checkout',
      color: 'cobalt',
      icon: 'code',
      pinned: true,
      archived: false,
      host_kind: 'node',
      device_id: 'dev_mac_01',
      device_name: 'MacBook Pro',
      online: true,
      manifest_drift: false,
      folders: [
        {
          id: 'fld_mac_aura',
          alias: 'aura',
          location: 'node',
          device_id: 'dev_mac_01',
          workspace_alias: 'aura',
          read_only: false,
          is_primary: true,
          sandbox_posture: 'host_os_core',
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
    },
    {
      id: 'proj_linux_infra',
      slug: 'linux-infra',
      name: 'Linux Infra',
      instructions: '',
      color: 'emerald',
      icon: 'terminal',
      pinned: false,
      archived: false,
      host_kind: 'node',
      device_id: 'dev_linux_02',
      device_name: 'Linux Workstation',
      online: true,
      manifest_drift: false,
      folders: [
        {
          id: 'fld_linux_infra',
          alias: 'infra',
          location: 'node',
          device_id: 'dev_linux_02',
          workspace_alias: 'infra',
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
      session_count: 0,
      created_at: '2026-12-20T08:00:00Z',
      updated_at: '2026-12-20T08:00:00Z',
    },
  ];
}

function createWorkspaceBridge(opts?: {
  targets?: NodeTarget[];
  projects?: ProjectView[];
  approvals?: ApprovalCard[];
  sendMessageError?: AuraApiError;
}) {
  const targets = opts?.targets ? [...opts.targets] : makeSampleTargets();
  const projects = opts?.projects ? [...opts.projects] : makeSampleNodeProjects();
  const approvals = opts?.approvals || [];

  return new MockRuntimeBridge((path, method, body) => {
    if (path === '/v1/app/web/me') {
      return {
        device_id: 'dev_web_1',
        owner_id: 'owner_1',
        device_name: 'Operator Browser',
        platform: 'web',
        capabilities: ['chat', 'approvals', 'canvas', 'voice', 'config_admin'],
        csrf_token: 'csrf_tok',
        mesh_status: {
          enabled: true,
          role: 'primary',
          node_name: 'station-1',
          is_leader: true,
          fencing_epoch: 12,
          peer_count: 1,
        },
      };
    }
    if (path === '/v1/app/personas') {
      return { default_agent_id: 'main', personas: [{ id: 'main', name: 'Aura', is_default: true }] };
    }
    if (path.startsWith('/v1/app/sessions') && method === 'GET' && !path.includes('/events')) {
      return {
        sessions: [
          {
            id: 'main/app/sess1111111111111111111111',
            agent_id: 'main',
            origin: 'app',
            title: 'Remote Session',
            created_at: '2026-12-20T08:00:00Z',
            updated_at: '2026-12-20T08:10:00Z',
            delivery_mode: 'queue',
          },
        ],
        has_more: false,
      };
    }
    if (path.includes('/events')) {
      return {
        session_id: 'main/app/sess1111111111111111111111',
        events: [],
        has_more_before: false,
        oldest_seq: 0,
        latest_seq: 0,
      };
    }
    if (path === '/v1/app/commands') return { commands: [], groups: [] };
    if (path === '/v1/app/approvals') return { approvals };
    if (path === '/v1/app/clarifications') return { clarifications: [] };
    if (path === '/v1/app/canvas/panels') return { panels: [] };
    if (path.startsWith('/v1/app/workspace/tree')) {
      return { root_label: 'aura', path: '', entries: [], truncated: false };
    }
    if (path.startsWith('/v1/app/projects') && method === 'GET') {
      return { projects, general_session_count: 1 };
    }
    if (path === '/v1/app/sessions' && method === 'POST') {
      const payload = body as { project_id?: string; agent_id?: string };
      const proj = projects.find((p) => p.id === payload.project_id);
      return {
        session: {
          id: 'main/app/sess2222222222222222222222',
          agent_id: payload.agent_id || 'main',
          origin: 'app',
          title: proj ? `Chat in ${proj.name}` : 'New Session',
          created_at: '2026-12-20T08:20:00Z',
          updated_at: '2026-12-20T08:20:00Z',
          delivery_mode: 'queue',
          project_id: payload.project_id || null,
          project_name: proj?.name,
          project_slug: proj?.slug,
          project_host_kind: proj?.host_kind,
          project_folder_count: proj?.folders.length,
        },
      };
    }
    if (path === '/v1/app/node/targets' && method === 'GET') {
      return { targets };
    }
    if (path.startsWith('/v1/app/sessions/') && method === 'PATCH' && !path.endsWith('/title') && !path.endsWith('/mode')) {
      const payload = body as { project_id?: string | null };
      return { session_id: 'main/app/sess1111111111111111111111', project_id: payload.project_id ?? null };
    }
    if (path.endsWith('/messages') && method === 'POST') {
      if (opts?.sendMessageError) {
        return opts.sendMessageError;
      }
      return { kind: 'turn', turn_id: 'turn_remote_1', session_id: 'main/app/sess1111111111111111111111', state: 'accepted' };
    }
    if (path === '/v1/app/node/dev_mac_01/panic' && method === 'POST') {
      targets[0] = { ...targets[0], panic_halted: true };
      return { device_id: 'dev_mac_01', panic_halted: true };
    }
    if (path === '/v1/app/operations/nodes.resume/preview' && method === 'POST') {
      return {
        operation_id: 'nodes.resume',
        request_digest: 'r'.repeat(64),
        preview_digest: 'p'.repeat(64),
        lines: ['Resume remote execution on dev_mac_01'],
        empty: false,
        unlock_required: true,
        risk: 'trust_grant',
        summary: 'Resume node',
        input: { device_id: 'dev_mac_01' },
      };
    }
    if (path === '/v1/app/operations/nodes.resume/challenge' && method === 'POST') {
      return {
        operation_id: 'nodes.resume',
        device_id: 'dev_web_1',
        nonce: 'c'.repeat(32),
        request_digest: 'r'.repeat(64),
        preview_digest: 'p'.repeat(64),
        expires_at: '2099-01-01T00:00:00Z',
      };
    }
    if (path === '/v1/app/node/dev_mac_01/resume' && method === 'POST') {
      targets[0] = { ...targets[0], panic_halted: false };
      return { device_id: 'dev_mac_01', panic_halted: false };
    }
    if (path === '/v1/app/pair/code' && method === 'POST') {
      const req = body as { requested_role: string; include_mesh?: boolean };
      const role = req.requested_role || 'executor';
      const meshFlag = req.include_mesh ? '1' : '0';
      const uri = `aura://pair?url=https%3A%2F%2Faura.kirana.dev&code=WXYZ-1234&fp=sha256:abcd1234&role=${role}&mesh=${meshFlag}`;
      return {
        code: 'WXYZ-1234',
        uri,
        cli_command: `aura node pair --role ${role} --uri '${uri}'`,
        requested_role: role,
        include_mesh: Boolean(req.include_mesh),
        fingerprint: 'sha256:abcd1234ef567890',
        expires_at: new Date(Date.now() + 295_000).toISOString(),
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
  });
}

describe('Remote Node Execution, Unified Project Picker, Offline Fail-Closed, Add Node Modal & Active Nodes', () => {
  it('supports unified Tune Project picker, top-bar active project pill, zero idle composer chrome, and live node.presence.changed fail-closed offline banner', async () => {
    window.history.replaceState({}, '', '/');
    window.localStorage.clear();
    const bridge = createWorkspaceBridge();
    const client = new AuraWorkspaceClient(bridge);

    render(<App initialClient={client} />);
    await waitFor(() => expect(screen.getByTestId('chat-workspace')).toBeInTheDocument());

    expect(screen.queryByTestId('active-override-chips')).not.toBeInTheDocument();
    expect(screen.getByTestId('active-project-pill')).toHaveTextContent('General');

    fireEvent.click(screen.getByRole('button', { name: 'Tune' }));
    expect(screen.getByTestId('tune-project-picker')).toBeInTheDocument();
    expect(screen.queryByTestId('tune-execution-target')).not.toBeInTheDocument();

    fireEvent.click(screen.getByTestId('project-option-proj_mac_aura'));
    await waitFor(() => expect(screen.getByTestId('active-project-pill')).toHaveTextContent('Mac Aura'));
    expect(screen.queryByTestId('active-override-chips')).not.toBeInTheDocument();

    const patchCall = bridge.calls
      .filter((c) => c.method === 'PATCH' && c.path.includes('/v1/app/sessions/'))
      .pop();
    expect(patchCall?.body).toEqual({
      project_id: 'proj_mac_aura',
    });

    const input = screen.getByLabelText('Message Aura');
    fireEvent.change(input, { target: { value: 'Check git status on laptop' } });
    fireEvent.click(screen.getByLabelText('Send message'));

    await waitFor(() =>
      expect(bridge.calls.some((c) => c.path.endsWith('/messages') && c.method === 'POST')).toBe(true),
    );
    const sendCall = bridge.calls.find((c) => c.path.endsWith('/messages') && c.method === 'POST');
    expect(sendCall?.body).toMatchObject({
      text: 'Check git status on laptop',
      project_id: 'proj_mac_aura',
    });
    expect('execution_target' in (sendCall?.body as Record<string, unknown>)).toBe(false);

    act(() => {
      bridge.emitFrame({
        ws_seq: 99,
        hub_epoch: 'ep1',
        stream: 'system',
        type: 'node.presence.changed',
        payload: {
          device_id: 'dev_mac_01',
          name: 'MacBook Pro',
          online: false,
          panic_halted: false,
        },
      });
    });

    await waitFor(() => expect(screen.getByTestId('project-unavailable-banner')).toBeInTheDocument());
    expect(screen.getByTestId('active-project-pill')).toHaveTextContent('Offline');

    fireEvent.change(input, { target: { value: 'Should be blocked fail-closed' } });
    expect(screen.getByLabelText('Send message')).toBeDisabled();

    fireEvent.click(screen.getByRole('button', { name: 'Switch to General' }));
    await waitFor(() => expect(screen.getByTestId('active-project-pill')).toHaveTextContent('General'));
    expect(screen.queryByTestId('project-unavailable-banner')).not.toBeInTheDocument();
    expect(screen.getByLabelText('Send message')).not.toBeDisabled();

    fireEvent.click(screen.getByLabelText('Send message'));
    await waitFor(() => {
      const msgCalls = bridge.calls.filter((c) => c.path.endsWith('/messages') && c.method === 'POST');
      expect(msgCalls.length).toBeGreaterThanOrEqual(2);
      expect(msgCalls[msgCalls.length - 1].body).toMatchObject({
        text: 'Should be blocked fail-closed',
      });
      expect((msgCalls[msgCalls.length - 1].body as { project_id?: string }).project_id).toBeUndefined();
    });
  });

  it('handles 409 remote_node_offline fail-closed without falling back to Station', async () => {
    window.history.replaceState({}, '', '/');
    window.localStorage.clear();
    const bridge = createWorkspaceBridge({
      sendMessageError: new AuraApiError(409, 'remote_node_offline', 'Target node went offline'),
    });
    const client = new AuraWorkspaceClient(bridge);

    render(<App initialClient={client} />);
    await waitFor(() => expect(screen.getByTestId('chat-workspace')).toBeInTheDocument());

    fireEvent.click(screen.getByRole('button', { name: 'Tune' }));
    fireEvent.click(screen.getByTestId('project-option-proj_linux_infra'));
    await waitFor(() => expect(screen.getByTestId('active-project-pill')).toHaveTextContent('Linux Infra'));

    fireEvent.change(screen.getByLabelText('Message Aura'), { target: { value: 'Run remote task' } });
    fireEvent.click(screen.getByLabelText('Send message'));

    await waitFor(() => expect(screen.getByTestId('project-unavailable-banner')).toBeInTheDocument());
    expect(screen.getByLabelText('Send message')).toBeDisabled();
  });

  it('displays Target Node, Workspace, honest Containment posture, and unified pairing role + Mesh key fingerprints on approval cards', () => {
    const cards: ApprovalCard[] = [
      {
        token_id: 'tok_remote_1',
        approval_id: 'apr_r1',
        kind: 'tool',
        risk_class: 'high',
        fresh_approval: true,
        unlock_required: true,
        session_id: 's1',
        turn_id: 't1',
        tool_name: 'shellexec.exec',
        tool_version: '1',
        arguments_digest: 'b'.repeat(64),
        card_text: 'Run pytest inside remote repo',
        target_device_id: 'dev_linux_02',
        target_device_name: 'Linux Workstation',
        target_os_platform: 'linux',
        workspace_alias: 'infra',
        workspace_root_path: '/srv/infra',
        sandbox_posture: 'linux_landlock',
        standing_allowed: false,
        state: 'pending',
        created_at: '2026-12-20T08:00:00Z',
        expires_at: '2026-12-20T08:10:00Z',
      },
      {
        token_id: 'tok_pair_1',
        approval_id: 'apr_p1',
        kind: 'device_pair',
        risk_class: 'trust_grant',
        fresh_approval: true,
        unlock_required: true,
        session_id: '',
        turn_id: '',
        tool_name: 'device.pair',
        tool_version: '1',
        arguments_digest: 'c'.repeat(64),
        card_text: 'Approve MacBook Studio pairing and E2EE Mesh Standby enrollment',
        target_device_name: 'MacBook Studio',
        target_os_platform: 'macos',
        sandbox_posture: 'host_os_core',
        requested_role: 'standalone',
        mesh_node_id: 'mesh-mac-studio',
        mesh_role: 'standby',
        mesh_sig_fingerprint: 'ed25519:aa11bb22',
        mesh_kem_fingerprint: 'mlkem768:cc33dd44',
        standing_allowed: false,
        state: 'pending',
        created_at: '2026-12-20T08:00:00Z',
        expires_at: '2026-12-20T08:10:00Z',
      },
    ];

    render(
      <TrustedApprovalOverlay
        approvals={cards}
        clarifications={[]}
        onResolveApproval={async () => undefined}
        onAnswerClarification={async () => undefined}
      />,
    );

    const execMeta = screen.getByTestId('approval-meta-tok_remote_1');
    expect(execMeta).toHaveTextContent('Linux Workstation (dev_linux_02)');
    expect(execMeta).toHaveTextContent('infra (/srv/infra)');
    expect(execMeta).toHaveTextContent('linux_landlock');

    const pairMeta = screen.getByTestId('approval-meta-tok_pair_1');
    expect(pairMeta).toHaveTextContent('MacBook Studio');
    expect(pairMeta).toHaveTextContent('host_os_core');
    expect(pairMeta).toHaveTextContent('standalone');
    expect(pairMeta).toHaveTextContent('ed25519:aa11bb22');
    expect(pairMeta).toHaveTextContent('mlkem768:cc33dd44');
  });

  it('opens + Add / Pair Node modal from Settings (Devices & Nodes and Mesh & Sync), calls POST /v1/app/pair/code, and renders QR URI, code, CLI command, fingerprint, and countdown', async () => {
    const bridge = createWorkspaceBridge();
    const client = new AuraWorkspaceClient(bridge);

    render(
      <SettingsHub
        client={client}
        initialSection="nodes"
        meshStatus={{
          enabled: true,
          role: 'primary',
          node_name: 'station-1',
          is_leader: true,
          fencing_epoch: 12,
          peer_count: 1,
        }}
      />,
    );

    await waitFor(() => {
      expect(screen.getByTestId('settings-nodes-screen')).toBeInTheDocument();
      expect(screen.getByText('MacBook Pro')).toBeInTheDocument();
    });

    fireEvent.click(screen.getByTestId('open-add-node-modal-btn'));
    expect(screen.getByTestId('add-node-modal')).toBeInTheDocument();

    fireEvent.click(screen.getByTestId('pair-role-standalone'));
    fireEvent.change(screen.getByLabelText(/Suggested Device Name/i), { target: { value: 'Work Laptop' } });
    fireEvent.click(screen.getByTestId('generate-pair-code-btn'));

    await waitFor(() => expect(screen.getByTestId('pair-code-result')).toBeInTheDocument());
    expect(screen.getByTestId('pair-setup-code')).toHaveTextContent('WXYZ-1234');
    expect(screen.getByTestId('pair-cli-command')).toHaveTextContent('aura node pair --role standalone');
    expect(screen.getByTestId('pair-uri-value')).toHaveTextContent('aura://pair?');
    expect(screen.getByTestId('pair-fingerprint')).toHaveTextContent('sha256:abcd1234ef567890');
    expect(screen.getByTestId('pair-code-countdown')).toHaveTextContent(/Expires in \d+:\d{2}/);

    const qrSvg = screen.getByTestId('pair-qr-svg');
    const qrVersion = Number(qrSvg.getAttribute('data-qr-version'));
    const qrSize = Number(qrSvg.getAttribute('data-qr-size'));
    expect(qrVersion).toBeGreaterThanOrEqual(5);
    expect(qrSize).toBe(qrVersion * 4 + 17);

    const encoded = encodeQrMatrix(
      'aura://pair?url=https%3A%2F%2Faura.kirana.dev&code=WXYZ-1234-9999&fp=sha256:' +
        'a'.repeat(64) +
        '&role=standalone&mesh=1',
    );
    expect(encoded.version).toBeGreaterThanOrEqual(7);
    expect(encoded.size).toBe(encoded.version * 4 + 17);
    expect(encoded.modules[0][0]).toBe(true);
    expect(encoded.modules[0][6]).toBe(true);
    expect(encoded.modules[3][3]).toBe(true);
    expect(encoded.modules[6][8]).toBe(true);
    expect(encoded.modules[6][9]).toBe(false);
    expect(encoded.modules[encoded.size - 8][8]).toBe(true);

    const pairCall = bridge.calls.find((c) => c.path === '/v1/app/pair/code' && c.method === 'POST');
    expect(pairCall?.body).toEqual({
      requested_role: 'standalone',
      include_mesh: true,
      suggested_name: 'Work Laptop',
    });

    fireEvent.click(screen.getByRole('button', { name: 'Done' }));
    fireEvent.click(screen.getByRole('button', { name: 'Mesh & Sync' }));
    await waitFor(() => expect(screen.getByTestId('settings-mesh-screen')).toBeInTheDocument());
    expect(screen.getByTestId('open-pair-mesh-modal-btn')).toBeInTheDocument();
  });

  it('supports Active Nodes Panic Halt, fresh Passkey Resume, and 1-tap Chat on Node in Operations Hub', async () => {
    window.history.replaceState({}, '', '/ops/nodes');
    const bridge = createWorkspaceBridge();
    const client = new AuraWorkspaceClient(bridge);

    render(<App initialClient={client} />);
    await waitFor(() => expect(screen.getByTestId('ops-nodes-tab')).toBeInTheDocument());
    expect(screen.getByTestId('active-node-card-dev_mac_01')).toBeInTheDocument();

    fireEvent.click(screen.getByTestId('panic-halt-node-dev_mac_01'));
    await waitFor(() =>
      expect(bridge.calls.some((c) => c.path === '/v1/app/node/dev_mac_01/panic' && c.method === 'POST')).toBe(true),
    );
    expect(screen.getByTestId('resume-node-dev_mac_01')).toBeInTheDocument();

    fireEvent.click(screen.getByTestId('resume-node-dev_mac_01'));
    await waitFor(() => expect(screen.getByRole('button', { name: 'Verify & Resume Node' })).toBeInTheDocument());
    fireEvent.click(screen.getByRole('button', { name: 'Verify & Resume Node' }));

    await waitFor(() =>
      expect(bridge.calls.some((c) => c.path === '/v1/app/node/dev_mac_01/resume' && c.method === 'POST')).toBe(true),
    );
    const resumeCall = bridge.calls.find((c) => c.path === '/v1/app/node/dev_mac_01/resume' && c.method === 'POST');
    expect(resumeCall?.body).toMatchObject({
      request_digest: 'r'.repeat(64),
      preview_digest: 'p'.repeat(64),
      unlock_proof: {
        nonce: 'c'.repeat(32),
        sig_format: 'p1363',
        signature_b64: 'c2lnbmF0dXJl',
      },
    });
    expect(bridge.calls.some((c) => c.path === '/v1/app/operations/nodes.resume/preview')).toBe(true);
    expect(bridge.calls.some((c) => c.path === '/v1/app/operations/nodes.resume/challenge')).toBe(true);

    fireEvent.click(screen.getByTestId('chat-on-node-dev_linux_02'));
    await waitFor(() => expect(screen.getByTestId('chat-workspace')).toBeInTheDocument());
    expect(screen.getByTestId('active-project-pill')).toHaveTextContent('Linux Infra');
    expect(screen.getByTestId('active-project-pill')).toHaveTextContent('Linux Workstation');
  });
});
