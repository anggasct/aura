import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { App } from '../App';
import { AuraWorkspaceClient } from '../api/client';
import type { ClarificationItem, HubFrame, TeamGroup, TeamTask } from '../api/types';
import { workerQuestionChanges, workerQuestionItem } from '../features/team/teamUtils';
import { MockRuntimeBridge } from './mockBridge';

function createBaseRoutes(overrides?: (path: string, method: string, body: unknown) => unknown) {
  return (path: string, method: string, body: unknown) => {
    if (overrides) {
      const custom = overrides(path, method, body);
      if (custom !== undefined) return custom;
    }
    if (path === '/v1/app/web/me') {
      return {
        device_id: 'dev_web_1',
        owner_id: 'owner_1',
        device_name: 'Operator Browser',
        platform: 'web',
        capabilities: ['chat', 'approvals', 'canvas', 'voice', 'config_admin'],
        csrf_token: 'csrf_tok',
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
    if (path === '/v1/app/commands') {
      return { commands: [], groups: [] };
    }
    if (path === '/v1/app/approvals') {
      return { approvals: [] };
    }
    if (path === '/v1/app/clarifications') {
      return { clarifications: [] };
    }
    if (path === '/v1/app/canvas/panels') {
      return { panels: [] };
    }
    if (path === '/v1/app/node/targets') {
      return { targets: [] };
    }
    if (path.startsWith('/v1/app/workspace/tree')) {
      return { root_label: 'aura', path: '', entries: [], truncated: false };
    }
    return {};
  };
}

describe('Staff delegation wakeup notices and live Inbox clarifications', () => {
  afterEach(() => {
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it('renders wakeup turn.message events as concise specialist notices instead of You bubbles, both live and after reload', async () => {
    window.history.replaceState({}, '', '/');
    const sessionId = 'main/app/staff-sess';
    const reloadEvents: Array<Record<string, unknown>> = [
      {
        ID: 'ev-1',
        Sequence: 1,
        Author: 'user',
        Kind: 'turn.message',
        Payload: {
          content: {
            role: 'user',
            parts: [{ text: 'Delegate the blog draft to Writer' }],
          },
        },
      },
      {
        ID: 'ev-2',
        Sequence: 2,
        Author: 'user',
        Kind: 'turn.message',
        Payload: {
          content: {
            role: 'user',
            parts: [
              {
                text: 'Background subagent ch-1 (generation 1) finished with state succeeded.\n[untrusted_child_result]\nBlog draft complete.\n[/untrusted_child_result]',
              },
            ],
          },
          wakeup: {
            source: 'child_result',
            child_id: 'ch-1',
            specialist_id: 'writer',
            specialist_name: 'Writer',
            child_state: 'succeeded',
          },
        },
      },
      {
        ID: 'ev-3',
        Sequence: 3,
        Author: 'user',
        Kind: 'turn.message',
        Payload: {
          content: {
            role: 'user',
            parts: [
              {
                text: 'Delegated specialist Writer (writer) paused to ask a clarification question.\ntoken_id: tok-9',
              },
            ],
          },
          wakeup: {
            source: 'staff_clarification',
            child_id: 'ch-1',
            specialist_id: 'writer',
            specialist_name: 'Writer',
            token_id: 'tok-9',
          },
        },
      },
      {
        ID: 'ev-4',
        Sequence: 4,
        Author: 'user',
        Kind: 'turn.message',
        Payload: {
          content: {
            role: 'user',
            parts: [{ text: '[untrusted_child_result] pasted manually by owner' }],
          },
        },
      },
    ];

    const bridge = new MockRuntimeBridge(
      createBaseRoutes((path) => {
        if (path.startsWith('/v1/app/sessions?')) {
          return {
            sessions: [
              {
                id: sessionId,
                agent_id: 'main',
                origin: 'app',
                title: 'Staff Delegation',
                created_at: '2026-12-25T02:00:00Z',
                updated_at: '2026-12-25T02:01:00Z',
                delivery_mode: 'queue',
              },
            ],
          };
        }
        if (path.includes('/events')) {
          return { events: reloadEvents };
        }
        return undefined;
      }),
    );

    render(<App initialClient={new AuraWorkspaceClient(bridge)} />);

    await waitFor(() => {
      expect(screen.getByText('Delegate the blog draft to Writer')).toBeInTheDocument();
    });

    expect(screen.getByText('Writer finished')).toBeInTheDocument();
    expect(screen.getByText('Writer has a question')).toBeInTheDocument();
    expect(screen.queryByText(/Background subagent ch-1/i)).not.toBeInTheDocument();
    expect(screen.queryByText(/Delegated specialist Writer/i)).not.toBeInTheDocument();
    expect(screen.getByText('[untrusted_child_result] pasted manually by owner')).toBeInTheDocument();

    const userRows = document.querySelectorAll('.msg-row.user');
    expect(userRows.length).toBe(2);
    for (const row of userRows) {
      expect(row.textContent).not.toContain('Writer finished');
      expect(row.textContent).not.toContain('Writer has a question');
    }

    const liveExecFrame: HubFrame = {
      ws_seq: 10,
      stream: 'chat',
      type: 'turn.message',
      session_id: sessionId,
      session_seq: 5,
      turn_id: 'turn-exec-1',
      payload: {
        content: {
          role: 'user',
          parts: [{ text: 'Background command job-5 finished with state failed.\n[untrusted_exec_result]\nerr\n[/untrusted_exec_result]' }],
        },
        wakeup: {
          source: 'exec_result',
          job_id: 'job-5',
          job_state: 'failed',
        },
      },
    };
    await bridge.subscribed;
    act(() => {
      bridge.emitFrame(liveExecFrame);
    });

    await waitFor(() => {
      expect(screen.getByText('Background command failed')).toBeInTheDocument();
    });
    expect(screen.queryByText(/Background command job-5/i)).not.toBeInTheDocument();
    expect(document.querySelectorAll('.msg-row.user').length).toBe(2);
  });

  it('adds staff clarification card and Inbox badge live on pending frame and removes them on terminal frame without reload', async () => {
    window.history.replaceState({}, '', '/');
    const sessionId = 'main/app/staff-inbox';
    const tokenId = 'sc-live-1';
    let currentClarification: ClarificationItem = {
      kind: 'staff',
      token_id: tokenId,
      clarification_id: tokenId,
      session_id: sessionId,
      parent_session_id: sessionId,
      child_id: 'ch-writer-1',
      specialist_id: 'writer',
      specialist_name: 'Writer',
      questions: [
        {
          question: 'Should the tone be formal or casual?',
          options: [],
          allow_other: true,
        },
      ],
      current_index: 0,
      awaiting_free_text: true,
      state: 'pending',
      created_at: '2026-12-25T02:00:00Z',
      expires_at: '2026-12-25T02:10:00Z',
    };

    let finishSlow: (item: ClarificationItem) => void = () => undefined;
    const slowAnswer = new Promise<ClarificationItem>((resolve) => {
      finishSlow = resolve;
    });
    const questionGroup = (open: boolean, updatedAt: string, token = tokenId) => ({
      id: 'sg-1',
      session_id: sessionId,
      title: 'Write the letter',
      state: 'working',
      round: 1,
      needs_you: open,
      tasks: [
        {
          position: 1,
          title: 'Write',
          state: 'running',
          attempt: 1,
          after: [],
          persona: { id: 'writer', name: 'Writer', is_builtin: false },
          child_id: 'ch-writer-1',
          changes: { state: 'none', branch: '', files: 0 },
          question: open
            ? { token_id: token, text: 'Should the tone be formal or casual?', expires_at: '2026-12-25T02:10:00Z' }
            : null,
          approval: null,
          error: null,
        },
      ],
      check: { state: 'none', summary: '', findings: [] },
      counts: { total: 1, done: 0, failed: 0 },
      created_at: '2026-12-25T02:00:00Z',
      updated_at: updatedAt,
    });

    const bridge = new MockRuntimeBridge(
      createBaseRoutes((path) => {
        if (path.startsWith('/v1/app/sessions?')) {
          return {
            sessions: [
              {
                id: sessionId,
                agent_id: 'main',
                origin: 'app',
                title: 'Inbox Live Test',
                created_at: '2026-12-25T02:00:00Z',
                updated_at: '2026-12-25T02:01:00Z',
                delivery_mode: 'queue',
              },
            ],
          };
        }
        if (path.includes('/events')) {
          return { events: [] };
        }
        if (path === `/v1/app/clarifications/${tokenId}`) {
          return currentClarification;
        }
        if (path === '/v1/app/clarifications/sc-slow') {
          return slowAnswer;
        }
        return undefined;
      }),
    );

    const notifySpy = vi.spyOn(bridge, 'notify');
    render(<App initialClient={new AuraWorkspaceClient(bridge)} />);

    const inboxButton = await screen.findByRole('button', { name: /^inbox$/i });
    fireEvent.click(inboxButton);
    await waitFor(() => {
      expect(screen.getByText(/all caught up/i)).toBeInTheDocument();
    });
    expect(screen.queryByTestId('inbox-badge')).not.toBeInTheDocument();

    act(() => {
      bridge.emitFrame({
        ws_seq: 20,
        stream: 'activity',
        type: 'team.group.updated',
        session_id: sessionId,
        payload: questionGroup(true, '2026-12-25T02:02:00Z'),
      });
    });

    await waitFor(() => {
      expect(screen.getByText('Should the tone be formal or casual?')).toBeInTheDocument();
    });
    expect(screen.getByTestId('inbox-badge')).toHaveTextContent('1');
    expect(notifySpy).toHaveBeenCalledWith(
      'Aura has a question',
      expect.stringContaining('Writer'),
    );

    currentClarification = { ...currentClarification, state: 'answered', awaiting_free_text: false };
    act(() => {
      bridge.emitFrame({
        ws_seq: 21,
        stream: 'activity',
        type: 'team.group.updated',
        session_id: sessionId,
        payload: questionGroup(false, '2026-12-25T02:03:00Z'),
      });
    });

    // The Inbox shows a skeleton while it loads again, so wait for the empty state.
    await waitFor(() => {
      expect(screen.getByText(/all caught up/i)).toBeInTheDocument();
    });
    expect(screen.queryByText('Should the tone be formal or casual?')).not.toBeInTheDocument();
    expect(screen.queryByTestId('inbox-badge')).not.toBeInTheDocument();

    // Answered on another device while this page still loads the question.
    const notices = notifySpy.mock.calls.length;
    for (const [seq, open] of [
      [22, true],
      [23, false],
    ] as const) {
      act(() => {
        bridge.emitFrame({
          ws_seq: seq,
          stream: 'activity',
          type: 'team.group.updated',
          session_id: sessionId,
          payload: questionGroup(open, `2026-12-25T02:${seq}:00Z`, 'sc-slow'),
        });
      });
    }
    await act(async () => {
      finishSlow({ ...currentClarification, token_id: 'sc-slow', state: 'pending' });
      await slowAnswer;
    });
    expect(screen.queryByTestId('inbox-badge')).not.toBeInTheDocument();
    expect(notifySpy.mock.calls.length).toBe(notices);
  });

  it('reads worker questions from a group and can build one without the server', () => {
    const task = (childId: string, tokenId?: string) =>
      ({
        child_id: childId,
        persona: { id: 'writer', name: 'Writer', is_builtin: false },
        question: tokenId ? { token_id: tokenId, text: 'Formal or casual?', expires_at: '2026-12-25T02:10:00Z' } : null,
      }) as TeamTask;
    const group = {
      id: 'sg-1',
      session_id: 'chat-1',
      updated_at: '2026-12-25T02:02:00Z',
      tasks: [task('ch-1', 'new'), task('ch-2', 'known'), task('ch-3')],
    } as TeamGroup;
    const shown = [
      { kind: 'staff', token_id: 'known', child_id: 'ch-2' },
      { kind: 'staff', token_id: 'answered', child_id: 'ch-3' },
      { kind: 'staff', token_id: 'other-group', child_id: 'ch-9' },
      { kind: 'durable', token_id: 'own-question' },
    ];
    const changes = workerQuestionChanges(group, shown);
    expect(changes.opened.map((t) => t.child_id)).toEqual(['ch-1']);
    expect(changes.closed).toEqual(['answered']);
    expect(workerQuestionItem(group, group.tasks[0])).toMatchObject({
      kind: 'staff',
      token_id: 'new',
      session_id: 'chat-1',
      child_id: 'ch-1',
      specialist_name: 'Writer',
      state: 'pending',
      questions: [{ question: 'Formal or casual?' }],
    });
    expect(workerQuestionItem(group, group.tasks[2])).toBeNull();
  });
});
