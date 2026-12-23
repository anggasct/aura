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
});
