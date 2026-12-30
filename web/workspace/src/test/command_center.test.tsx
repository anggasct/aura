import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { AuraWorkspaceClient } from '../api/client';
import type { HubFrame } from '../api/types';
import { CommandCenterScreen } from '../features/agents/CommandCenterScreen';
import { MockRuntimeBridge } from './mockBridge';

describe('Command Center Live Agents, Trace, Worktree & Staff Clarifications', () => {
  it('renders activity runs, checklists, specialist transcripts, live HubStreamActivity updates, and staff clarification answering', async () => {
    const bridge = new MockRuntimeBridge((path, method) => {
      if (path.startsWith('/v1/app/activity/runs') && !path.includes('/trace')) {
        return {
          generated_at: '2026-12-20T08:00:00Z',
          runs: [
            {
              kind: 'center',
              id: 'run_42',
              title: 'Refactor Storage Engine',
              state: 'running',
              focus: 'Running unit tests',
              background: true,
              tokens_used: 12450,
              cost_micros: 18000,
              tainted: false,
              steps: [
                { position: 1, title: 'Audit SQLite migrations', status: 'done', owner_worker: 'dev-db', updated_at: '2026-12-20T08:01:00Z' },
                { position: 2, title: 'Verify race tests', status: 'in_progress', owner_worker: 'verifier-1', updated_at: '2026-12-20T08:02:00Z' },
              ],
              workers: [
                {
                  name: 'dev-db',
                  role: 'specialist',
                  child_id: 'child_1',
                  agent_id: 'coder',
                  state: 'running',
                  tainted: false,
                  tokens_used: 8000,
                  cost_micros: 12000,
                  worktree_branch: 'wt/storage-v2',
                  updated_at: '2026-12-20T08:02:00Z',
                },
              ],
              worktree_summary: {
                branch: 'wt/storage-v2',
                commits_ahead: 3,
                dirty: false,
                harvest_state: 'ready',
              },
              created_at: '2026-12-20T08:00:00Z',
              updated_at: '2026-12-20T08:02:00Z',
            },
          ],
          pending_staff_clarifications: [
            {
              token_id: 'staff_tok_1',
              child_id: 'child_1',
              specialist_id: 'coder',
              specialist_name: 'DB Specialist',
              question: 'Should we keep WAL synchronous=NORMAL?',
              state: 'pending',
              created_at: '2026-12-20T08:02:00Z',
              expires_at: '2026-12-20T08:12:00Z',
            },
          ],
        };
      }
      if (path.startsWith('/v1/app/activity/runs/center/run_42/trace')) {
        return {
          kind: 'center',
          id: 'run_42',
          state: 'running',
          events: [
            { sequence: 1, kind: 'tool.completed', tool_name: 'go_test', summary: 'All 14 SQLite tests passed', created_at: '2026-12-20T08:02:00Z' },
          ],
          board_messages: [
            {
              run_id: 'run_42',
              seq: 1,
              sender_role: 'specialist',
              sender_name: 'dev-db',
              body: 'Schema v123 verified cleanly',
              tainted: false,
              created_at: '2026-12-20T08:02:00Z',
            },
          ],
        };
      }
      if (path === '/v1/app/clarifications/staff_tok_1/answer' && method === 'POST') {
        return { clarification: { token_id: 'staff_tok_1', state: 'answered' }, terminal: true };
      }
      return {};
    });

    const client = new AuraWorkspaceClient(bridge);
    const onInspectDiff = vi.fn();

    const { rerender } = render(
      <CommandCenterScreen client={client} latestActivityFrame={null} onInspectWorktreeDiff={onInspectDiff} />,
    );

    await waitFor(() => expect(screen.getAllByText('Refactor Storage Engine').length).toBeGreaterThanOrEqual(1));
    expect(screen.getByText('Audit SQLite migrations')).toBeInTheDocument();
    await waitFor(() => expect(screen.getByText('All 14 SQLite tests passed')).toBeInTheDocument());
    expect(screen.getAllByText(/wt\/storage-v2/).length).toBeGreaterThanOrEqual(1);

    fireEvent.click(screen.getByRole('tab', { name: /Board/i }));
    await waitFor(() => expect(screen.getByText('Schema v123 verified cleanly')).toBeInTheDocument());

    fireEvent.click(screen.getByRole('button', { name: /Inspect Worktree Diff/i }));
    expect(onInspectDiff).toHaveBeenCalledWith('wt/storage-v2');

    const liveFrame: HubFrame = {
      stream: 'activity',
      type: 'activity.center.message',
      payload: {
        run_id: 'run_42',
        seq: 2,
        sender_role: 'verifier',
        sender_name: 'verifier-1',
        body: 'Zero data races confirmed',
        tainted: false,
        created_at: '2026-12-20T08:03:00Z',
      },
    };
    rerender(
      <CommandCenterScreen client={client} latestActivityFrame={liveFrame} onInspectWorktreeDiff={onInspectDiff} />,
    );
    await waitFor(() => expect(screen.getByText('Zero data races confirmed')).toBeInTheDocument());

    fireEvent.change(screen.getByLabelText('Answer for DB Specialist'), { target: { value: 'Yes, keep NORMAL' } });
    fireEvent.click(screen.getByRole('button', { name: 'Answer Clarification' }));
    await waitFor(() => expect(screen.queryByTestId('staff-clarification-staff_tok_1')).not.toBeInTheDocument());
    expect(bridge.calls.some((c) => c.path === '/v1/app/clarifications/staff_tok_1/answer')).toBe(true);
  });

  it('steers active delegated persona runs via staff.message with optional interrupt', async () => {
    const executed: Array<Record<string, unknown>> = [];
    const bridge = new MockRuntimeBridge((path, method, body) => {
      if (path.startsWith('/v1/app/activity/runs') && method === 'GET') {
        return {
          runs: [
            {
              kind: 'staff',
              id: 'child_eng_1',
              parent_session_id: 'sess_owner_1',
              name: 'Engineer',
              state: 'running',
              focus: 'Running unit tests',
              background: true,
              tokens_used: 1800,
              cost_micros: 400,
              tainted: false,
              created_at: '2026-12-23T08:00:00Z',
              updated_at: '2026-12-23T08:01:00Z',
            },
            {
              kind: 'staff',
              id: 'child_res_2',
              name: 'Researcher',
              state: 'running',
              focus: 'Checking docs',
              background: true,
              tokens_used: 400,
              cost_micros: 100,
              tainted: false,
              created_at: '2026-12-23T08:02:00Z',
              updated_at: '2026-12-23T08:03:00Z',
            },
          ],
          pending_staff_clarifications: [],
        };
      }
      if (path.startsWith('/v1/app/activity/trace')) {
        return { kind: 'staff', id: 'child_eng_1', state: 'running', events: [] };
      }
      if (path === '/v1/app/operations/staff.message' && method === 'POST') {
        executed.push((body || {}) as Record<string, unknown>);
        return { ok: true, data: { child_id: 'child_eng_1', delivered_mode: 'interrupted', state: 'running' } };
      }
      return {};
    });

    render(
      <CommandCenterScreen
        client={new AuraWorkspaceClient(bridge)}
        activeSessionId="sess_unrelated_active"
        latestActivityFrame={null}
      />,
    );
    await waitFor(() => expect(screen.getByTestId('steer-run-bar')).toBeInTheDocument());
    expect(screen.getByTestId('steer-run-btn')).toHaveTextContent('Send Follow-up');
    fireEvent.click(screen.getByTestId('steer-mode-interrupt'));
    expect(screen.getByTestId('steer-run-btn')).toHaveTextContent('Interrupt & Steer');
    fireEvent.change(screen.getByTestId('steer-run-input'), { target: { value: 'Skip integration tests for now' } });
    fireEvent.click(screen.getByTestId('steer-run-btn'));

    await waitFor(() => expect(executed).toHaveLength(1));
    expect(executed[0]).toMatchObject({
      session_id: 'sess_owner_1',
      input: {
        child_id: 'child_eng_1',
        message: 'Skip integration tests for now',
        interrupt: true,
        background: true,
      },
    });

    fireEvent.click(screen.getByTestId('activity-run-child_res_2'));
    await waitFor(() => expect(screen.getByTestId('steer-run-btn')).toHaveTextContent('Send Follow-up'));
    expect((screen.getByTestId('steer-run-input') as HTMLInputElement).value).toBe('');
    fireEvent.change(screen.getByTestId('steer-run-input'), { target: { value: 'All chats follow-up' } });
    fireEvent.click(screen.getByTestId('steer-run-btn'));

    await waitFor(() => expect(executed).toHaveLength(2));
    expect(executed[1]).toMatchObject({
      input: {
        child_id: 'child_res_2',
        message: 'All chats follow-up',
        interrupt: false,
        background: true,
      },
    });
    expect(executed[1].session_id).toBeUndefined();
  });

  it('keeps what is typed as soon as the message box appears', async () => {
    const executed: Array<Record<string, unknown>> = [];
    const bridge = new MockRuntimeBridge((path, method, body) => {
      if (path.startsWith('/v1/app/activity/runs') && method === 'GET') {
        return {
          runs: [
            {
              kind: 'staff',
              id: 'child_eng_1',
              name: 'Engineer',
              state: 'running',
              background: true,
              tokens_used: 1800,
              cost_micros: 400,
              tainted: false,
              created_at: '2026-12-23T08:00:00Z',
              updated_at: '2026-12-23T08:01:00Z',
            },
          ],
          pending_staff_clarifications: [],
        };
      }
      if (path === '/v1/app/operations/staff.message' && method === 'POST') {
        executed.push((body || {}) as Record<string, unknown>);
        return { ok: true, data: { child_id: 'child_eng_1', state: 'running' } };
      }
      return {};
    });
    render(<CommandCenterScreen client={new AuraWorkspaceClient(bridge)} latestActivityFrame={null} />);

    // Type in the same turn the box first shows up, before anything else runs.
    let typed = false;
    await waitFor(() => {
      const input = screen.getByTestId('steer-run-input');
      if (typed) return;
      typed = true;
      fireEvent.change(input, { target: { value: 'Skip integration tests' } });
    });

    expect((screen.getByTestId('steer-run-input') as HTMLInputElement).value).toBe('Skip integration tests');
    fireEvent.click(screen.getByTestId('steer-run-btn'));
    await waitFor(() => expect(executed).toHaveLength(1));
  });
});
