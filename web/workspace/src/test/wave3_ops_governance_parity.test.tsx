import { useState } from 'react';
import { describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { AuraWorkspaceClient } from '../api/client';
import type { InboxListResponse } from '../api/types';
import { InboxScreen, type InboxTabId } from '../features/inbox/InboxScreen';
import { OperationsHubScreen } from '../features/ops/OperationsHubScreen';
import { CommandCenterScreen } from '../features/agents/CommandCenterScreen';
import { FiduciaryPrivacyPanel } from '../features/settings/FiduciaryPrivacyPanel';
import { IntegrationsTrustPanel } from '../features/settings/IntegrationsTrustPanel';
import { MeshSettingsScreen } from '../features/settings/MeshSettingsScreen';
import { SessionsSettingsScreen } from '../features/settings/SessionsSettingsScreen';
import { MockRuntimeBridge } from './mockBridge';

describe('Wave 3 Standalone Inbox, 7-Tab Operations, Governance & Live Agents Parity', () => {
  it('renders standalone Inbox with real Go ReviewerAssessment signal, Recommended option, Updates via view=updates, and Done', async () => {
    const onAskAbout = vi.fn();
    let updatesRequested = false;
    const bridge = new MockRuntimeBridge((path) => {
      if (path.startsWith('/v1/app/inbox?view=updates')) {
        updatesRequested = true;
        return {
          view: 'updates',
          needs: 2,
          updates_unseen: 1,
          items: [
            {
              id: 'upd_brief_1',
              kind: 'update',
              group: 'update',
              status: 'open',
              title: 'Your morning brief',
              summary: 'Your calendar has 2 meetings today.',
              created_at: '2026-12-22T09:05:00Z',
              update: {
                kind: 'brief',
                text: 'Your calendar has 2 meetings today.',
                unseen: true,
              },
              technical: { producer: 'proactive', extra: 'bc_1' },
            },
          ],
        } satisfies InboxListResponse;
      }
      if (path.startsWith('/v1/app/inbox?view=done')) {
        return {
          view: 'done',
          needs: 2,
          updates_unseen: 0,
          items: [
            {
              id: 'tok_done_1',
              token_id: 'tok_done_1',
              kind: 'permission',
              group: 'waits',
              status: 'approved',
              title: 'Updated README.md',
              created_at: '2026-12-22T08:00:00Z',
              decided_at: '2026-12-22T08:01:00Z',
            },
          ],
          done_summary: { standing_rules: [], reviewer_decisions_30d: 0 },
        } satisfies InboxListResponse;
      }
      if (path.startsWith('/v1/app/inbox')) {
        return {
          view: 'needs',
          needs: 2,
          updates_unseen: 0,
          items: [
            {
              id: 'tok_pending_1',
              token_id: 'tok_pending_1',
              kind: 'permission',
              group: 'waits',
              status: 'open',
              title: 'Run test suite',
              created_at: '2026-12-22T09:00:00Z',
              reviewer: {
                signal: 'routine',
                summary: 'Read-only test command inside workspace.',
                flagged: false,
              },
            },
            {
              id: 'clar_1',
              token_id: 'clar_1',
              kind: 'question',
              group: 'waits',
              status: 'open',
              title: 'Which branch should we deploy?',
              created_at: '2026-12-22T09:00:00Z',
              question: {
                kind: 'turn',
                token_id: 'clar_1',
                prompt: 'Which branch should we deploy?',
                questions: [
                  {
                    id: 'q1',
                    prompt: 'Which branch should we deploy?',
                    recommended_index: 0,
                    options: [
                      { label: 'main', description: 'Production branch' },
                      { label: 'staging', description: 'Preview environment' },
                    ],
                  },
                ],
              },
            },
          ],
        } satisfies InboxListResponse;
      }
      return {};
    });

    const client = new AuraWorkspaceClient(bridge);
    function StatefulInbox() {
      const [tab, setTab] = useState<InboxTabId>('needs_you');
      return (
        <InboxScreen
          client={client}
          activeTab={tab}
          onSelectTab={setTab}
          onAskAbout={onAskAbout}
        />
      );
    }

    render(<StatefulInbox />);

    await waitFor(() =>
      expect(screen.getByTestId('reviewer-assessment-tok_pending_1')).toHaveTextContent('Looks safe'),
    );
    expect(screen.getByTestId('reviewer-assessment-tok_pending_1')).toHaveTextContent('Read-only test command');
    fireEvent.click(screen.getByRole('button', { name: /Which branch should we deploy\?/i }));
    expect(screen.getByText(/Recommended/)).toBeInTheDocument();
    expect(screen.getByText(/Production branch/)).toBeInTheDocument();

    fireEvent.click(screen.getByRole('tab', { name: /Updates/i }));
    await waitFor(() => expect(screen.getByText('Your calendar has 2 meetings today.')).toBeInTheDocument());
    expect(updatesRequested).toBe(true);
    fireEvent.click(screen.getByTestId('update-ask-upd_brief_1'));
    expect(onAskAbout).toHaveBeenCalledWith(
      expect.objectContaining({
        about: { inbox_update: 'upd_brief_1' },
        title: 'Your morning brief',
      }),
    );

    fireEvent.click(screen.getByRole('tab', { name: /Done/i }));
    await waitFor(() => expect(screen.getByText('Updated README.md')).toBeInTheDocument());
  });

  it('operates interactive Schedules (unlock cron.confirm), Workflows (inspect->approve), Handoffs, Goals, Active Nodes (no slash desktop panic + Smart Home pending), and Memory & Vault', async () => {
    const calledOps: Array<{ path: string; body: unknown }> = [];
    const onPanic = vi.fn(async () => undefined);
    const bridge = new MockRuntimeBridge((path, _method, body) => {
      if (path.startsWith('/v1/app/operations/')) {
        calledOps.push({ path: path.replace('/v1/app/operations/', ''), body });
      }
      if (path === '/v1/app/operations/cron.list') {
        return {
          data: {
            rows: [{ id: 'job_1', name: 'Morning Digest', schedule: '0 8 * * *', state: 'active', tainted: true }],
          },
        };
      }
      if (path === '/v1/app/operations/cron.confirm/preview') {
        return {
          operation_id: 'cron.confirm',
          request_digest: 'r'.repeat(64),
          preview_digest: 'p'.repeat(64),
          lines: ['Confirm job_1'],
          empty: false,
          unlock_required: false,
          risk: 'trust_grant',
          summary: 'Confirm schedule',
          input: { id: 'job_1' },
        };
      }
      if (path === '/v1/app/operations/workflow.runs') {
        return { data: { rows: [{ id: 'wf_1', definition: 'deploy', status: 'suspended', goal: 'Release v2' }] } };
      }
      if (path === '/v1/app/operations/workflow.inspect') {
        return { data: { awaiting_step_id: 'step_approve_prod', awaiting_step_kind: 'approval' }, lines: ['step_approve_prod: waiting'] };
      }
      if (path === '/v1/app/operations/workflow.approve/preview') {
        return {
          operation_id: 'workflow.approve',
          request_digest: 'r'.repeat(64),
          preview_digest: 'p'.repeat(64),
          lines: ['Approve step_approve_prod'],
          empty: false,
          unlock_required: false,
          risk: 'trust_grant',
          summary: 'Approve workflow',
          input: { run_id: 'wf_1', step: 'step_approve_prod' },
        };
      }
      if (path === '/v1/app/operations/handoff.list') {
        return { data: { rows: [{ session: 'tg_guest_1', channel: 'Telegram', summary: 'Customer asking pricing' }] } };
      }
      if (path === '/v1/app/operations/goals.list') {
        return { data: { rows: [{ id: 'goal_1', title: 'Launch v2', status: 'active', budget_micros: 5_000_000 }] } };
      }
      if (path === '/v1/app/operations/home.list') {
        return {
          data: {
            rows: [{ entity_id: 'light.office', name: 'Office Lamp', domain: 'light', status: 'pending', area_name: 'Study' }],
          },
        };
      }
      if (path === '/v1/app/operations/limitations.list') {
        return { data: { rows: [{ id: 'lim_1', title: 'Avoid raw IDs', summary: 'Never expose internal IDs', status: 'open' }] } };
      }
      if (path === '/v1/app/operations/limitations.promote-eval/preview') {
        return {
          operation_id: 'limitations.promote-eval',
          request_digest: 'r'.repeat(64),
          preview_digest: 'p'.repeat(64),
          lines: ['Promote lim_1'],
          empty: false,
          unlock_required: false,
          risk: 'trust_grant',
          summary: 'Promote limitation',
          input: body && typeof body === 'object' ? (body as { input?: unknown }).input : {},
        };
      }
      if (path === '/v1/app/operations/profile.review') {
        return { data: { rows: [{ id: 'fact_1', key: 'timezone', value: 'Asia/Jakarta', status: 'candidate' }] } };
      }
      return { data: { rows: [] } };
    });

    const onContinue = vi.fn();
    render(
      <OperationsHubScreen
        client={new AuraWorkspaceClient(bridge)}
        me={{
          device_id: 'dev_1',
          owner_id: 'owner_1',
          device_name: 'Web',
          platform: 'web',
          capabilities: ['chat', 'approvals'],
        }}
        initialTab="schedules"
        activeSessionId="main/app/chat_with_slash"
        onDesktopPanic={onPanic}
        onContinueInChat={onContinue}
      />,
    );

    await waitFor(() => expect(screen.getByTestId('cron-job-job_1')).toBeInTheDocument());
    fireEvent.click(screen.getByRole('button', { name: 'Confirm' }));
    await waitFor(() => expect(calledOps.some((c) => c.path === 'cron.confirm/preview')).toBe(true));
    await waitFor(() => expect(calledOps.some((c) => c.path === 'cron.confirm')).toBe(true));

    fireEvent.click(screen.getByTestId('ops-tab-workflows'));
    await waitFor(() => expect(screen.getByTestId('workflow-approve-wf_1')).toBeInTheDocument());
    fireEvent.click(screen.getByTestId('workflow-approve-wf_1'));
    await waitFor(() => expect(calledOps.some((c) => c.path === 'workflow.inspect')).toBe(true));
    await waitFor(() =>
      expect(
        calledOps.some(
          (c) =>
            c.path === 'workflow.approve' &&
            JSON.stringify(c.body).includes('"step":"step_approve_prod"'),
        ),
      ).toBe(true),
    );

    fireEvent.click(screen.getByTestId('ops-tab-handoffs'));
    await waitFor(() => expect(screen.getByTestId('handoff-card-tg_guest_1')).toBeInTheDocument());
    fireEvent.change(screen.getByLabelText('Reply to handoff tg_guest_1'), { target: { value: 'Happy to help!' } });
    fireEvent.click(screen.getByRole('button', { name: 'Reply' }));
    await waitFor(() => expect(calledOps.some((c) => c.path === 'handoff.reply')).toBe(true));

    fireEvent.click(screen.getByTestId('ops-tab-goals'));
    await waitFor(() => expect(screen.getByTestId('goal-card-goal_1')).toBeInTheDocument());
    fireEvent.click(screen.getByRole('button', { name: 'Continue in Chat' }));
    expect(onContinue).toHaveBeenCalledWith(expect.stringContaining('Launch v2'));

    fireEvent.click(screen.getByTestId('ops-tab-active_nodes'));
    await waitFor(() => expect(screen.getByTestId('ops-desktop-panic-bar')).toBeInTheDocument());
    fireEvent.click(screen.getByRole('button', { name: /Emergency Desktop Stop/i }));
    await waitFor(() => expect(onPanic).toHaveBeenCalledWith('desktop_active'));

    fireEvent.click(screen.getByRole('tab', { name: /Smart Home/i }));
    await waitFor(() => expect(screen.getByText('Office Lamp')).toBeInTheDocument());
    expect(screen.getByRole('button', { name: 'Allow' })).toBeInTheDocument();
    expect(
      calledOps.some((c) => c.path === 'home.list' && JSON.stringify(c.body).includes('"include_pending":true')),
    ).toBe(true);

    fireEvent.click(screen.getByTestId('ops-tab-memory_vault'));
    await waitFor(() => expect(screen.getByTestId('profile-fact-fact_1')).toBeInTheDocument());

    fireEvent.click(screen.getByTestId('ops-tab-health_evolution'));
    fireEvent.click(screen.getByRole('tab', { name: 'Limitations' }));
    await waitFor(() => expect(screen.getByRole('button', { name: 'Promote to Eval' })).toBeInTheDocument());
    fireEvent.click(screen.getByRole('button', { name: 'Promote to Eval' }));
    await waitFor(() =>
      expect(
        calledOps.some(
          (c) =>
            c.path === 'limitations.promote-eval/preview' &&
            JSON.stringify(c.body).includes('"turns":["Never expose internal IDs"]') &&
            !JSON.stringify(c.body).includes('"prompt"'),
        ),
      ).toBe(true),
    );
  });

  it('wires Live Agents canonical filters, Steer, Worktree Merge (cherry-pick), and Open Parent Session', async () => {
    const opsCalled: Array<{ path: string; body: unknown }> = [];
    const onOpenParent = vi.fn();
    const bridge = new MockRuntimeBridge((path, _method, body) => {
      opsCalled.push({ path, body });
      if (path.startsWith('/v1/app/activity/runs') && !path.includes('/trace')) {
        return {
          runs: [
            {
              kind: 'center',
              id: 'run_active',
              title: 'Build Release',
              state: 'running',
              parent_session_id: 'main/app/parent_1',
              background: true,
              tokens_used: 500,
              cost_micros: 0,
              tainted: false,
              created_at: '2026-12-22T09:00:00Z',
              updated_at: '2026-12-22T09:01:00Z',
            },
            {
              kind: 'child',
              id: 'child_done',
              title: 'Add Tests',
              state: 'succeeded',
              background: true,
              tokens_used: 200,
              cost_micros: 0,
              tainted: false,
              worktree_summary: { branch: 'wt/tests', commits_ahead: 2, dirty: false },
              created_at: '2026-12-22T08:00:00Z',
              updated_at: '2026-12-22T08:05:00Z',
            },
          ],
          pending_staff_clarifications: [],
        };
      }
      if (path.includes('/trace')) {
        return { kind: 'center', id: 'run_active', state: 'running', events: [], board_messages: [] };
      }
      if (path === '/v1/app/operations/children.merge/preview') {
        return {
          operation_id: 'children.merge',
          request_digest: 'r'.repeat(64),
          preview_digest: 'p'.repeat(64),
          lines: ['Merge wt/tests'],
          empty: false,
          unlock_required: false,
          risk: 'destructive',
          summary: 'Merge worktree',
          input: { id: 'child_done', strategy: 'cherry-pick', cleanup: true },
        };
      }
      return { data: { ok: true } };
    });

    render(
      <CommandCenterScreen
        client={new AuraWorkspaceClient(bridge)}
        latestActivityFrame={null}
        activeSessionId="main/app/parent_1"
        onOpenParentSession={onOpenParent}
      />,
    );

    await waitFor(() => expect(screen.getByRole('heading', { name: 'Live Agents' })).toBeInTheDocument());
    expect(screen.getByTestId('live-agents-kind-staff')).toHaveTextContent('Delegated');
    expect(screen.getByTestId('live-agents-kind-command')).toHaveTextContent('Command Runs');
    expect(screen.queryByTestId('live-agents-kind-subagent')).not.toBeInTheDocument();

    fireEvent.click(screen.getByTestId('open-parent-session-btn'));
    expect(onOpenParent).toHaveBeenCalledWith('main/app/parent_1');

    fireEvent.change(screen.getByTestId('steer-run-input'), { target: { value: 'Prioritize unit tests' } });
    fireEvent.click(screen.getByTestId('steer-run-btn'));
    await waitFor(() =>
      expect(opsCalled.some((c) => c.path === '/v1/app/operations/center.steer')).toBe(true),
    );

    fireEvent.click(screen.getByTestId('activity-run-child_done'));
    await waitFor(() => expect(screen.getByTestId('worktree-harvest-bar')).toBeInTheDocument());
    fireEvent.change(screen.getByTestId('worktree-merge-strategy'), { target: { value: 'cherry-pick' } });
    fireEvent.click(screen.getByTestId('worktree-merge-btn'));
    await waitFor(() =>
      expect(opsCalled.some((c) => c.path === '/v1/app/operations/children.merge')).toBe(true),
    );
  });

  it('wires FiduciaryPrivacyPanel (real trust-status rows + grants + PII scrub), IntegrationsTrustPanel (real MCP tools), MeshSettingsScreen (real node_id + unlocked revoke), and SessionsSettingsScreen (comma-separated capabilities grant)', async () => {
    const calls: Array<{ path: string; body: unknown }> = [];
    const bridge = new MockRuntimeBridge((path, _method, body) => {
      calls.push({ path, body });
      if (path === '/v1/app/operations/constitution.show') {
        return { data: { halted: false, estate: { enabled: true, status: 'ok' } }, lines: ['Active'] };
      }
      if (path === '/v1/app/operations/constitution.trust-status') {
        return { data: { rows: [{ operation_class: 'messaging', effective_level: 'L0' }] } };
      }
      if (path === '/v1/app/operations/constitution.trust-promote/preview') {
        return {
          operation_id: 'constitution.trust-promote',
          request_digest: 'r'.repeat(64),
          preview_digest: 'p'.repeat(64),
          lines: ['Promote messaging to L1'],
          empty: false,
          unlock_required: false,
          risk: 'trust_grant',
          summary: 'Promote trust',
          input: { operation_class: 'messaging', target_level: 'L1', replay_passed: true },
        };
      }
      if (path === '/v1/app/operations/delegation.grants-list') {
        return {
          data: {
            rows: [{ grant_id: 'gr_1', actor_id: 'assistant-travel', scopes: ['calendar.read', 'mail.draft'] }],
          },
        };
      }
      if (path === '/v1/app/operations/privacy.test-scrub') {
        return { data: { scrubbed: 'Contact [REDACTED_EMAIL]' }, lines: [] };
      }
      if (path === '/v1/app/operations/mcp.list') {
        return { data: { rows: [{ server: 'github', transport: 'stdio', trust_state: 'trusted', tools: 'a,b,c' }] } };
      }
      if (path === '/v1/app/operations/mesh.peers-list') {
        return { data: { rows: [{ node_id: 'mesh_peer_1', name: 'Studio Mac', role: 'standby', status: 'active' }] } };
      }
      if (path === '/v1/app/operations/mesh.peers-revoke/preview') {
        return {
          operation_id: 'mesh.peers-revoke',
          request_digest: 'r'.repeat(64),
          preview_digest: 'p'.repeat(64),
          lines: ['Revoke mesh_peer_1'],
          empty: false,
          unlock_required: false,
          risk: 'trust_grant',
          summary: 'Revoke peer',
          input: { node_id: 'mesh_peer_1' },
        };
      }
      if (path === '/v1/app/web/sessions') return { sessions: [] };
      if (path === '/v1/app/operations/devices.list') {
        return { data: { rows: [{ id: 'dev_phone_01', name: 'Pixel 9', platform: 'android', status: 'active' }] } };
      }
      if (path === '/v1/app/operations/devices.grant/preview') {
        return {
          operation_id: 'devices.grant',
          request_digest: 'r'.repeat(64),
          preview_digest: 'p'.repeat(64),
          lines: ['Grant approvals'],
          empty: false,
          unlock_required: false,
          risk: 'trust_grant',
          summary: 'Grant capabilities',
          input: { id: 'dev_phone_01', capabilities: 'approvals' },
        };
      }
      if (path === '/v1/app/node/targets') return { targets: [] };
      return { data: { rows: [] }, lines: [] };
    });

    const client = new AuraWorkspaceClient(bridge);
    const { unmount } = render(<FiduciaryPrivacyPanel client={client} deviceId="dev_1" />);
    await waitFor(() => expect(screen.getByTestId('trust-row-messaging')).toBeInTheDocument());
    expect(screen.getByTestId('delegation-grant-gr_1')).toHaveTextContent('assistant-travel');
    expect(screen.getByTestId('delegation-grant-gr_1')).toHaveTextContent('calendar.read, mail.draft');
    fireEvent.click(screen.getByRole('button', { name: 'Promote to L1' }));
    await waitFor(() =>
      expect(calls.some((c) => c.path === '/v1/app/operations/constitution.trust-promote')).toBe(true),
    );
    fireEvent.change(screen.getByTestId('pii-scrub-input'), { target: { value: 'Contact alice@example.com' } });
    fireEvent.click(screen.getByTestId('pii-scrub-btn'));
    await waitFor(() => expect(screen.getByTestId('pii-scrub-result')).toHaveTextContent('Contact [REDACTED_EMAIL]'));
    unmount();

    const { unmount: unmountInt } = render(<IntegrationsTrustPanel client={client} deviceId="dev_1" />);
    fireEvent.click(screen.getByRole('tab', { name: /MCP Servers/i }));
    await waitFor(() => expect(screen.getByTestId('mcp-row-github')).toHaveTextContent('3 pinned tool(s)'));
    unmountInt();

    const { unmount: unmountMesh } = render(<MeshSettingsScreen client={client} deviceId="dev_1" />);
    await waitFor(() => expect(screen.getByTestId('mesh-peer-mesh_peer_1')).toHaveTextContent('Studio Mac'));
    fireEvent.click(screen.getByRole('button', { name: 'Revoke' }));
    await waitFor(() => expect(calls.some((c) => c.path === '/v1/app/operations/mesh.peers-revoke/preview')).toBe(true));
    await waitFor(() => expect(calls.some((c) => c.path === '/v1/app/operations/mesh.peers-revoke')).toBe(true));
    unmountMesh();

    render(<SessionsSettingsScreen client={client} currentDeviceId="dev_web_1" />);
    await waitFor(() => expect(screen.getByTestId('grant-paired-app-dev_phone_01')).toBeInTheDocument());
    fireEvent.click(screen.getByTestId('grant-paired-app-dev_phone_01'));
    fireEvent.click(screen.getByRole('button', { name: 'Confirm Grant' }));
    await waitFor(() =>
      expect(
        calls.some(
          (c) =>
            c.path === '/v1/app/operations/devices.grant/preview' &&
            JSON.stringify(c.body).includes('"capabilities":"approvals"'),
        ),
      ).toBe(true),
    );
  });
});
