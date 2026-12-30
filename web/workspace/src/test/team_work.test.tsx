/// <reference types="vite/client" />
import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import manifestRaw from '../../../../testdata/golden/app-contracts.json?raw';
import { App } from '../App';
import { AuraApiError, AuraWorkspaceClient } from '../api/client';
import type { ApprovalCard, SessionListItem, TeamGroup, TeamTask } from '../api/types';
import { ChatWorkspace } from '../features/chat/ChatWorkspace';
import { OtherChatNotice } from '../features/team/OtherChatNotice';
import { TeamScreen } from '../features/team/TeamScreen';
import { TeamTaskDetail } from '../features/team/TeamTaskDetail';
import { WorkCard } from '../features/team/WorkCard';
import {
  BANNED_EVERYDAY_RE,
  compareRfc3339,
  formatTeamFocusTool,
  isTeamGroupFinishedToday,
  mergeTeamGroup,
  mergeTeamGroups,
  msUntilNextOwnerMidnight,
  reconcileTeamGroups,
  resolveOwnerTimeZone,
} from '../features/team/teamUtils';
import { MockRuntimeBridge } from './mockBridge';

const BANNED_EVERYDAY_TERMS = BANNED_EVERYDAY_RE;

function assertNoBannedEverydayCopy(container: HTMLElement) {
  const clone = container.cloneNode(true) as HTMLElement;
  clone.querySelectorAll('[data-testid="team-technical-details"]').forEach((el) => el.remove());
  const visibleText = clone.textContent || '';
  expect(visibleText).not.toMatch(BANNED_EVERYDAY_TERMS);
}

function makeTask(overrides: Partial<TeamTask> = {}): TeamTask {
  return {
    position: 1,
    title: 'Draft the email',
    state: 'running',
    attempt: 1,
    after: [],
    persona: { id: 'writer', name: 'Writer', is_builtin: false },
    child_id: 'ch-1',
    focus_tool: 'read_file',
    started_at: '2026-12-26T09:00:00Z',
    completed_at: null,
    cost_micros: 12000,
    private: false,
    stale_input: false,
    preview: '',
    error: null,
    changes: { state: 'none', branch: '', files: 0 },
    question: null,
    approval: null,
    ...overrides,
  };
}

function makeGroup(overrides: Partial<TeamGroup> = {}): TeamGroup {
  return {
    id: 'sg-1',
    session_id: 'main/app/sess-1',
    session_title: 'Email about the delay',
    title: 'Email and contract check',
    state: 'working',
    round: 1,
    queued: false,
    needs_you: false,
    tainted: false,
    counts: { total: 2, done: 0, failed: 0 },
    spent_micros: 24000,
    max_cost_micros: 2000000,
    cost_known: true,
    tasks: [
      makeTask({
        position: 1,
        title: 'Draft the email',
        persona: { id: 'writer', name: 'Writer', is_builtin: false },
        child_id: 'ch-1',
        focus_tool: 'read_file',
      }),
      makeTask({
        position: 2,
        title: 'Check the contract',
        persona: { id: 'reviewer', name: 'BuiltInReviewer', is_builtin: true },
        child_id: 'ch-2',
        focus_tool: 'unrecognized_internal_tool_xyz',
      }),
    ],
    check: { state: 'none', summary: '', findings: [] },
    created_at: '2026-12-26T09:00:00Z',
    updated_at: '2026-12-26T09:02:00Z',
    completed_at: null,
    ...overrides,
  };
}

function baseAppRoutes(overrides?: (path: string, method: string, body: unknown) => unknown) {
  return (path: string, method: string, body: unknown) => {
    if (overrides) {
      const custom = overrides(path, method, body);
      if (custom !== undefined) return custom;
    }
    if (path === '/v1/app/web/me') {
      return {
        device_id: 'dev_web_1',
        owner_id: 'owner_1',
        device_name: 'Owner Browser',
        platform: 'web',
        capabilities: ['chat', 'approvals', 'canvas', 'voice', 'config_admin'],
        csrf_token: 'csrf_1',
      };
    }
    if (path === '/v1/app/personas') {
      return {
        default_agent_id: 'main',
        personas: [{ id: 'main', name: 'Aura', is_default: true }],
      };
    }
    if (path.startsWith('/v1/app/projects')) return { projects: [], general_session_count: 1 };
    if (path === '/v1/app/commands') return { commands: [], groups: [] };
    if (path === '/v1/app/approvals') return { approvals: [] };
    if (path === '/v1/app/clarifications') return { clarifications: [] };
    if (path === '/v1/app/canvas/panels') return { panels: [] };
    if (path === '/v1/app/node/targets') return { targets: [] };
    if (path.startsWith('/v1/app/inbox')) {
      return { view: 'needs', needs: 0, updates_unseen: 0, items: [] };
    }
    if (path.startsWith('/v1/app/team/groups')) {
      return { generated_at: '2026-12-26T09:02:00Z', groups: [] };
    }
    if (path.startsWith('/v1/app/workspace/tree')) {
      return { root_label: 'aura', path: '', entries: [], truncated: false };
    }
    return {};
  };
}

describe('Team Work contracts, monotonic sync, anchoring, notice, Team screen, and state matrix', () => {
  afterEach(() => {
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
    window.history.replaceState({}, '', '/');
  });

  it('matches real-server Team REST endpoints, WS frames, and operations in app-contracts.json', () => {
    const manifest = JSON.parse(manifestRaw) as {
      rest_endpoints: Array<{ method: string; path: string; response_fields?: string[] }>;
      ws_frames: { streams: string[]; server_types: string[] };
      operations: Array<{ id: string }>;
    };

    const routes = manifest.rest_endpoints.map((e) => `${e.method} ${e.path}`);
    expect(routes).toContain('GET /v1/app/team/groups');
    expect(routes).toContain('GET /v1/app/team/groups/:group_id');
    expect(routes).toContain('GET /v1/app/team/tasks/:child_id');
    expect(manifest.ws_frames.streams).toContain('activity');
    expect(manifest.ws_frames.server_types).toContain('team.group.updated');

    const opIds = new Set(manifest.operations.map((o) => o.id));
    for (const id of [
      'staff.cancel',
      'staff.finish',
      'staff.retry',
      'staff.extend',
      'staff.message',
      'children.merge',
      'children.discard',
    ]) {
      expect(opIds.has(id)).toBe(true);
    }
  });

  it('enforces monotonic updated_at merging with nanosecond & timezone precision and reconciles pruned server groups', () => {
    expect(
      compareRfc3339('2026-12-26T09:02:00.000000100Z', '2026-12-26T09:02:00.000000200Z'),
    ).toBeLessThan(0);
    expect(
      compareRfc3339('2026-12-26T16:02:00+07:00', '2026-12-26T09:02:00Z'),
    ).toBe(0);

    const newer = makeGroup({
      id: 'sg-mono',
      state: 'done',
      counts: { total: 2, done: 2, failed: 0 },
      updated_at: '2026-12-26T09:05:00.000500000Z',
    });
    const older = makeGroup({
      id: 'sg-mono',
      state: 'working',
      counts: { total: 2, done: 1, failed: 0 },
      updated_at: '2026-12-26T09:05:00.000100000Z',
    });
    const pruned = makeGroup({ id: 'sg-pruned', updated_at: '2026-12-26T08:00:00Z' });
    const anchoredOld = makeGroup({ id: 'sg-old-anchored', updated_at: '2026-12-20T08:00:00Z' });

    const afterNewer = mergeTeamGroup([], newer);
    const afterOlder = mergeTeamGroup(afterNewer, older);
    expect(afterOlder).toHaveLength(1);
    expect(afterOlder[0].state).toBe('done');
    expect(afterOlder[0].updated_at).toBe(newer.updated_at);

    const afterOlderList = mergeTeamGroups(afterNewer, [older]);
    expect(afterOlderList[0].state).toBe('done');

    const reconciled = reconcileTeamGroups(
      [newer, pruned, anchoredOld],
      [older],
      new Set(['sg-old-anchored']),
    );
    expect(reconciled.map((g) => g.id)).toEqual(['sg-mono', 'sg-old-anchored']);
    expect(reconciled[0].state).toBe('done');

    expect(formatTeamFocusTool('read_file')).toBe('Read file');
    expect(formatTeamFocusTool('unknown_custom_tool')).toBe('Working');
    expect(formatTeamFocusTool('')).toBe('Working');
  });

  it('anchors WorkCard on aura_staff_delegate functionResponse and command.result (never legacy tool.completed), keeps >1 day old settled groups across reload, and syncs live updates + reconnect', async () => {
    window.history.replaceState({}, '', '/chat/main%2Fapp%2Fsess-anchor');
    const sessionId = 'main/app/sess-anchor';
    const oldGroup = makeGroup({
      id: 'sg-old-2days',
      session_id: sessionId,
      title: 'Quarterly audit',
      state: 'done',
      counts: { total: 1, done: 1, failed: 0 },
      tasks: [
        makeTask({
          position: 1,
          title: 'Verify Q3 numbers',
          state: 'done',
          persona: { id: 'analyst', name: 'Analyst', is_builtin: false },
          child_id: 'ch-old-1',
        }),
      ],
      check: { state: 'unavailable', summary: '', findings: [] },
      created_at: '2026-12-23T08:00:00Z',
      updated_at: '2026-12-23T08:15:00Z',
      completed_at: '2026-12-23T08:15:00Z',
    });

    const liveGroupWorking = makeGroup({
      id: 'sg-live-cmd',
      session_id: sessionId,
      title: 'Website check',
      state: 'working',
      counts: { total: 1, done: 0, failed: 0 },
      tasks: [
        makeTask({
          position: 1,
          title: 'Scan landing page',
          state: 'running',
          persona: { id: 'researcher', name: 'BuiltInResearcher', is_builtin: true },
          child_id: 'ch-live-1',
        }),
      ],
      updated_at: '2026-12-26T09:10:00Z',
    });

    const liveGroupDone = makeGroup({
      ...liveGroupWorking,
      state: 'done',
      counts: { total: 1, done: 1, failed: 0 },
      tasks: [
        makeTask({
          position: 1,
          title: 'Scan landing page',
          state: 'done',
          persona: { id: 'researcher', name: 'BuiltInResearcher', is_builtin: true },
          child_id: 'ch-live-1',
        }),
      ],
      updated_at: '2026-12-26T09:12:00Z',
      completed_at: '2026-12-26T09:12:00Z',
    });

    let groupListFetches = 0;
    let currentListGroups: TeamGroup[] = [];

    const bridge = new MockRuntimeBridge(
      baseAppRoutes((path) => {
        if (path.startsWith('/v1/app/sessions?')) {
          return {
            sessions: [
              {
                id: sessionId,
                agent_id: 'main',
                origin: 'app',
                title: 'Anchor Chat',
                created_at: '2026-12-23T08:00:00Z',
                updated_at: '2026-12-26T09:00:00Z',
                delivery_mode: 'queue',
                team: { working: 0, needs_you: 0 },
              },
            ],
          };
        }
        if (path.includes('/events')) {
          return {
            session_id: sessionId,
            latest_seq: 4,
            events: [
              {
                ID: 'e1',
                Sequence: 1,
                Author: 'user',
                Kind: 'turn.message',
                Payload: { content: { role: 'user', parts: [{ text: 'Audit Q3 numbers' }] } },
              },
              {
                ID: 'e2',
                Sequence: 2,
                Author: 'user',
                Kind: 'turn.message',
                Payload: {
                  content: {
                    role: 'user',
                    parts: [
                      {
                        functionResponse: {
                          id: 'fc-1',
                          name: 'aura_staff_delegate',
                          response: { group_id: oldGroup.id },
                        },
                      },
                    ],
                  },
                },
              },
              {
                ID: 'e3',
                Sequence: 3,
                Author: 'system',
                Kind: 'tool.completed',
                Payload: {
                  tool_name: 'aura_staff_delegate',
                  output: JSON.stringify({ group_id: 'sg-legacy-ignored' }),
                },
              },
              {
                ID: 'e4',
                Sequence: 4,
                Author: 'aura',
                Kind: 'turn.message',
                Payload: { content: { role: 'model', parts: [{ text: 'Here is the audit result.' }] } },
              },
            ],
          };
        }
        if (path.startsWith('/v1/app/team/groups?')) {
          groupListFetches += 1;
          return { generated_at: '2026-12-26T09:12:00Z', groups: currentListGroups };
        }
        if (path === `/v1/app/team/groups/${oldGroup.id}`) {
          return oldGroup;
        }
        if (path === '/v1/app/team/groups/sg-legacy-ignored') {
          return makeGroup({ id: 'sg-legacy-ignored', session_id: 'other-session', title: 'Should Not Anchor' });
        }
        return undefined;
      }),
    );

    const { container } = render(<App initialClient={new AuraWorkspaceClient(bridge)} />);

    await waitFor(() => {
      expect(screen.getByTestId(`team-work-card-${oldGroup.id}`)).toBeInTheDocument();
    });
    expect(screen.queryByTestId('team-work-card-sg-legacy-ignored')).not.toBeInTheDocument();

    const transcriptText = screen.getByRole('log', { name: 'Conversation transcript' }).textContent || '';
    const userPos = transcriptText.indexOf('Audit Q3 numbers');
    const cardPos = transcriptText.indexOf('Quarterly audit');
    const replyPos = transcriptText.indexOf('Here is the audit result.');
    expect(userPos).toBeGreaterThanOrEqual(0);
    expect(cardPos).toBeGreaterThan(userPos);
    expect(replyPos).toBeGreaterThan(cardPos);
    expect(screen.getByText('Not checked')).toBeInTheDocument();

    await bridge.subscribed;
    act(() => {
      bridge.emitFrame({
        ws_seq: 10,
        stream: 'chat',
        type: 'command.result',
        session_id: sessionId,
        payload: {
          command_id: 'cmd-del-1',
          operation_id: 'staff.delegate',
          lines: ['Started team work'],
          data: { group_id: liveGroupWorking.id },
        },
      });
      bridge.emitFrame({
        ws_seq: 11,
        stream: 'activity',
        type: 'team.group.updated',
        payload: liveGroupWorking as unknown as Record<string, unknown>,
      });
    });

    await waitFor(() => {
      expect(screen.getByTestId(`team-work-card-${liveGroupWorking.id}`)).toBeInTheDocument();
    });
    expect(screen.getByTestId(`session-team-mark-${sessionId}`)).toHaveTextContent('Working');
    expect(screen.queryByText('BuiltInResearcher')).not.toBeInTheDocument();

    act(() => {
      bridge.emitFrame({
        ws_seq: 12,
        stream: 'activity',
        type: 'team.group.updated',
        payload: liveGroupDone as unknown as Record<string, unknown>,
      });
    });
    await waitFor(() => {
      expect(screen.getByTestId(`team-work-card-${liveGroupWorking.id}`)).toHaveTextContent('Done');
    });

    act(() => {
      bridge.emitFrame({
        ws_seq: 13,
        stream: 'activity',
        type: 'team.group.updated',
        payload: liveGroupWorking as unknown as Record<string, unknown>,
      });
    });
    expect(screen.getByTestId(`team-work-card-${liveGroupWorking.id}`)).toHaveTextContent('Done');
    expect(screen.queryByTestId(`session-team-mark-${sessionId}`)).not.toBeInTheDocument();

    const fetchesBeforeSync = groupListFetches;
    currentListGroups = [liveGroupDone];
    act(() => {
      bridge.emitFrame({
        ws_seq: 14,
        stream: 'system',
        type: 'sync.required',
        payload: {},
      });
    });
    await waitFor(() => {
      expect(groupListFetches).toBeGreaterThan(fetchesBeforeSync);
    });

    assertNoBannedEverydayCopy(container);
  });

  it('shows chat list marks and calm notice from another chat with Answer jump, plus /agents redirect to /team', async () => {
    window.history.replaceState({}, '', '/chat/main%2Fapp%2Fsess-current');
    const sessCurrent = 'main/app/sess-current';
    const sessOther = 'main/app/sess-other';
    const otherGroup = makeGroup({
      id: 'sg-other',
      session_id: sessOther,
      session_title: 'Email about the delay',
      title: 'Email and contract check',
      state: 'working',
      needs_you: true,
      tasks: [
        makeTask({
          position: 1,
          title: 'Draft the email',
          state: 'running',
          persona: { id: 'writer', name: 'Writer', is_builtin: false },
          question: {
            token_id: 'tok-q-other',
            text: 'How well do you know this client?',
            expires_at: '2026-12-26T10:00:00Z',
          },
        }),
      ],
    });

    const bridge = new MockRuntimeBridge(
      baseAppRoutes((path) => {
        if (path.startsWith('/v1/app/sessions?')) {
          return {
            sessions: [
              {
                id: sessCurrent,
                agent_id: 'main',
                origin: 'app',
                title: 'Weekend in Bandung',
                created_at: '2026-12-26T08:00:00Z',
                updated_at: '2026-12-26T09:00:00Z',
                delivery_mode: 'queue',
                team: { working: 1, needs_you: 0 },
              },
              {
                id: sessOther,
                agent_id: 'main',
                origin: 'app',
                title: 'Email about the delay',
                created_at: '2026-12-26T08:00:00Z',
                updated_at: '2026-12-26T08:50:00Z',
                delivery_mode: 'queue',
                team: { working: 1, needs_you: 1 },
              },
            ],
          };
        }
        if (path.startsWith('/v1/app/team/groups?')) {
          return { generated_at: '2026-12-26T09:02:00Z', groups: [otherGroup] };
        }
        if (path.includes('/events')) {
          return { session_id: sessCurrent, latest_seq: 0, events: [] };
        }
        return undefined;
      }),
    );

    const { container, unmount } = render(<App initialClient={new AuraWorkspaceClient(bridge)} />);

    await waitFor(() => {
      expect(screen.getByTestId('other-chat-notice')).toBeInTheDocument();
    });
    expect(screen.getByTestId('other-chat-notice')).toHaveTextContent('How well do you know this client?');
    expect(screen.getByTestId('other-chat-notice')).toHaveTextContent('In Email about the delay');
    expect(screen.getByTestId(`session-team-mark-${sessCurrent}`)).toHaveTextContent('Working');
    expect(screen.getByTestId(`session-team-mark-${sessOther}`)).toHaveTextContent('Needs you');
    assertNoBannedEverydayCopy(container);

    fireEvent.click(screen.getByTestId('other-chat-answer-btn'));
    await waitFor(() => {
      expect(screen.getByTestId(`team-work-card-${otherGroup.id}`)).toBeInTheDocument();
    });
    expect(screen.queryByTestId('other-chat-notice')).not.toBeInTheDocument();

    unmount();

    window.history.replaceState({}, '', '/agents');
    const redirectView = render(<App initialClient={new AuraWorkspaceClient(bridge)} />);
    await waitFor(() => {
      expect(screen.getByTestId('team-screen')).toBeInTheDocument();
    });
    expect(window.location.pathname).toBe('/team');
    assertNoBannedEverydayCopy(redirectView.container);
  });

  it('covers all 14 rows of the state matrix with exact text, actions, and API payloads, and enforces the everyday copy ban', async () => {
    const executedOps: Array<{ path: string; body: unknown }> = [];
    const approvalCard: ApprovalCard = {
      token_id: 'tok-app-1',
      approval_id: 'ap-1',
      kind: 'turn',
      risk_class: 'effect',
      fresh_approval: false,
      unlock_required: false,
      session_id: 'main/app/sess-1',
      turn_id: 'turn-1',
      tool_name: 'write_file',
      tool_version: '1',
      arguments_digest: 'dig-1',
      card_text: 'Send email to client',
      ask: { title: 'Send email to client?', detail: 'To: dewi@example.com' },
      standing_allowed: false,
      state: 'pending',
      created_at: '2026-12-26T09:00:00Z',
      expires_at: '2026-12-26T09:30:00Z',
    };

    const bridge = new MockRuntimeBridge((path, method, body) => {
      if (method === 'POST') {
        executedOps.push({ path, body });
      }
      if (path === `/v1/app/approvals/${approvalCard.token_id}`) {
        return approvalCard;
      }
      if (path.startsWith('/v1/app/team/tasks/ch-priv')) {
        return {
          group_id: 'sg-priv',
          task: makeTask({ child_id: 'ch-priv', private: true, state: 'done', title: 'Local tax note' }),
          asked: 'Summarize local tax notes',
          output: 'Private local calculation ready.',
          events: [],
        };
      }
      if (path.endsWith('/preview')) {
        return {
          operation_id: 'children.merge',
          request_digest: 'r'.repeat(64),
          preview_digest: 'p'.repeat(64),
          lines: ['Merge changes'],
          empty: false,
          unlock_required: false,
          risk: 'destructive',
          summary: 'Merge',
          input: (body as { input?: unknown })?.input,
        };
      }
      return { ok: true, lines: [] };
    });
    const client = new AuraWorkspaceClient(bridge);
    const onOpenTask = vi.fn();

    const row1 = render(
      <WorkCard group={makeGroup()} client={client} onOpenTask={onOpenTask} />,
    );
    expect(screen.getByText('Working on 2 things')).toBeInTheDocument();
    expect(screen.getByText('Draft the email')).toBeInTheDocument();
    expect(screen.getByText('Check the contract')).toBeInTheDocument();
    expect(screen.getByText(/Writer/)).toBeInTheDocument();
    expect(screen.queryByText(/BuiltInReviewer/)).not.toBeInTheDocument();
    expect(screen.getByText(/Read file/)).toBeInTheDocument();
    expect(screen.getByText(/^Working,/)).toBeInTheDocument();
    expect(screen.queryByText(/unrecognized_internal_tool_xyz/)).not.toBeInTheDocument();
    assertNoBannedEverydayCopy(row1.container);
    fireEvent.click(screen.getByRole('button', { name: /Details/i }));
    expect(onOpenTask).toHaveBeenCalledWith('sg-1', 1);
    fireEvent.click(screen.getByTestId('work-card-stop-sg-1'));
    await waitFor(() =>
      expect(executedOps).toContainEqual(
        expect.objectContaining({
          path: '/v1/app/operations/staff.cancel',
          body: expect.objectContaining({ input: { group_id: 'sg-1' } }),
        }),
      ),
    );
    row1.unmount();

    const row2 = render(
      <WorkCard
        group={makeGroup({ id: 'sg-q', state: 'working', queued: true })}
        client={client}
      />,
    );
    expect(screen.getByText('Starts in a moment')).toBeInTheDocument();
    expect(screen.getByTestId('work-card-stop-sg-q')).toHaveTextContent('Stop');
    assertNoBannedEverydayCopy(row2.container);
    row2.unmount();

    const row3 = render(
      <WorkCard
        group={makeGroup({
          id: 'sg-ask',
          state: 'working',
          needs_you: true,
          tasks: [
            makeTask({
              position: 1,
              title: 'Draft the email',
              question: {
                token_id: 'tok-q-1',
                text: 'Keep it formal or friendly?',
                expires_at: '2026-12-26T10:00:00Z',
              },
            }),
            makeTask({
              position: 2,
              title: 'Send draft',
              approval: { token_id: 'tok-app-1', summary: 'Send email to client?' },
            }),
          ],
        })}
        approvals={[approvalCard]}
        client={client}
      />,
    );
    expect(screen.getByText('Keep it formal or friendly?')).toBeInTheDocument();
    fireEvent.change(screen.getByLabelText('Answer for Draft the email'), {
      target: { value: 'Keep it friendly' },
    });
    fireEvent.click(screen.getByTestId('team-question-submit-tok-q-1'));
    await waitFor(() =>
      expect(executedOps).toContainEqual(
        expect.objectContaining({
          path: '/v1/app/clarifications/tok-q-1/answer',
          body: { status: 'free_text', free_text: 'Keep it friendly' },
        }),
      ),
    );
    expect(screen.getByRole('button', { name: 'Allow' })).toBeInTheDocument();
    expect(screen.getByRole('button', { name: "Don't allow" })).toBeInTheDocument();
    fireEvent.click(screen.getByTestId('team-approval-allow-tok-app-1'));
    await waitFor(() =>
      expect(executedOps).toContainEqual(
        expect.objectContaining({
          path: '/v1/app/approvals/tok-app-1/resolve',
          body: expect.objectContaining({ action: 'approve', arguments_digest: 'dig-1' }),
        }),
      ),
    );
    assertNoBannedEverydayCopy(row3.container);
    row3.unmount();

    const row4 = render(
      <WorkCard group={makeGroup({ id: 'sg-chk', state: 'checking' })} client={client} />,
    );
    expect(screen.getByText('Checking the result')).toBeInTheDocument();
    expect(screen.getByTestId('work-card-finish-sg-chk')).toHaveTextContent('Show it now');
    expect(screen.getByTestId('work-card-stop-sg-chk')).toHaveTextContent('Stop');
    fireEvent.click(screen.getByTestId('work-card-finish-sg-chk'));
    await waitFor(() =>
      expect(executedOps).toContainEqual(
        expect.objectContaining({
          path: '/v1/app/operations/staff.finish',
          body: expect.objectContaining({ input: { group_id: 'sg-chk' } }),
        }),
      ),
    );
    assertNoBannedEverydayCopy(row4.container);
    row4.unmount();

    const row5 = render(
      <WorkCard
        group={makeGroup({
          id: 'sg-part',
          state: 'partial',
          counts: { total: 3, done: 2, failed: 1 },
          tasks: [
            makeTask({ position: 1, title: 'Part 1', state: 'done' }),
            makeTask({ position: 2, title: 'Part 2', state: 'done' }),
            makeTask({
              position: 3,
              title: 'Hotel site',
              state: 'failed',
              error: { code: 'network_error', message: 'Could not open the hotel site.', retryable: true },
            }),
          ],
        })}
        client={client}
      />,
    );
    expect(screen.getByText('2 of 3 parts are ready')).toBeInTheDocument();
    expect(screen.getAllByText(/Could not open the hotel site/i).length).toBeGreaterThan(0);
    fireEvent.click(screen.getByTestId('work-card-retry-sg-part'));
    await waitFor(() =>
      expect(executedOps).toContainEqual(
        expect.objectContaining({
          path: '/v1/app/operations/staff.retry',
          body: expect.objectContaining({ input: { group_id: 'sg-part' } }),
        }),
      ),
    );
    assertNoBannedEverydayCopy(row5.container);
    row5.unmount();

    const row6 = render(
      <WorkCard
        group={makeGroup({
          id: 'sg-fail',
          state: 'failed',
          counts: { total: 1, done: 0, failed: 1 },
          tasks: [
            makeTask({
              position: 1,
              title: 'Check contract',
              state: 'failed',
              error: { code: 'exotic_unknown_code', message: 'raw staff sub-agent error', retryable: true },
            }),
          ],
        })}
        client={client}
      />,
    );
    expect(screen.getByText("This didn't work out")).toBeInTheDocument();
    expect(screen.getAllByText('Something went wrong').length).toBeGreaterThan(0);
    expect(screen.getByTestId('team-technical-details')).toHaveTextContent('exotic_unknown_code');
    expect(screen.getByTestId('work-card-retry-sg-fail')).toHaveTextContent('Try again');
    assertNoBannedEverydayCopy(row6.container);
    row6.unmount();

    const row7 = render(
      <WorkCard
        group={makeGroup({
          id: 'sg-lim',
          state: 'paused_limit',
          needs_you: true,
          counts: { total: 6, done: 4, failed: 0 },
          spent_micros: 2000000,
          max_cost_micros: 2000000,
        })}
        client={client}
      />,
    );
    expect(screen.getByText('Paused at $2.00')).toBeInTheDocument();
    expect(screen.getByText(/4 of 6 parts are done\. 2 left\./)).toBeInTheDocument();
    expect(screen.getByTestId('work-card-extend-sg-lim')).toHaveTextContent('Allow $1 more');
    expect(screen.getByTestId('work-card-finish-sg-lim')).toHaveTextContent('Finish with these 4');
    fireEvent.click(screen.getByTestId('work-card-extend-sg-lim'));
    await waitFor(() =>
      expect(executedOps).toContainEqual(
        expect.objectContaining({
          path: '/v1/app/operations/staff.extend',
          body: expect.objectContaining({
            input: { group_id: 'sg-lim', amount_micros: 1000000 },
          }),
        }),
      ),
    );
    assertNoBannedEverydayCopy(row7.container);
    row7.unmount();

    const row8 = render(
      <WorkCard
        group={makeGroup({
          id: 'sg-stop',
          state: 'cancelled',
          counts: { total: 2, done: 1, failed: 0 },
          tasks: [
            makeTask({ position: 1, title: 'Email draft', state: 'done' }),
            makeTask({ position: 2, title: 'Contract check', state: 'cancelled' }),
          ],
        })}
        client={client}
      />,
    );
    expect(screen.getAllByText('Stopped').length).toBeGreaterThan(0);
    expect(screen.getByText(/Kept: Email draft/)).toBeInTheDocument();
    expect(screen.getByTestId('work-card-continue-sg-stop')).toHaveTextContent('Continue');
    fireEvent.click(screen.getByTestId('work-card-continue-sg-stop'));
    await waitFor(() =>
      expect(executedOps).toContainEqual(
        expect.objectContaining({
          path: '/v1/app/operations/staff.retry',
          body: expect.objectContaining({ input: { group_id: 'sg-stop' } }),
        }),
      ),
    );
    assertNoBannedEverydayCopy(row8.container);
    row8.unmount();

    const row9and10 = render(
      <WorkCard
        group={makeGroup({
          id: 'sg-priv',
          state: 'done',
          counts: { total: 1, done: 1, failed: 0 },
          cost_known: false,
          tasks: [
            makeTask({
              position: 1,
              title: 'Local tax note',
              state: 'done',
              child_id: 'ch-priv',
              private: true,
              changes: { state: 'ready', branch: 'aura/child/ch-priv', files: 3 },
            }),
          ],
          check: { state: 'unavailable', summary: '', findings: [] },
        })}
        client={client}
        onInspectWorktreeDiff={vi.fn()}
      />,
    );
    expect(screen.getByText('Kept on this computer')).toBeInTheDocument();
    expect(screen.getByText('Not checked')).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Read' })).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Read' }));
    await waitFor(() =>
      expect(screen.getByText('Private local calculation ready.')).toBeInTheDocument(),
    );
    expect(screen.getByTestId('team-merge-ch-priv')).toHaveTextContent('Use these changes');
    expect(screen.getByTestId('team-diff-ch-priv')).toHaveTextContent('See them first');
    expect(screen.getByTestId('team-discard-ch-priv')).toHaveTextContent('Throw away');
    assertNoBannedEverydayCopy(row9and10.container);
    row9and10.unmount();

    const noop = vi.fn();
    const row11 = render(
      <TeamScreen
        client={client}
        groups={[]}
        loading
        loadError={null}
        onSelectTask={noop}
        onClearSelectedTask={noop}
        onOpenChat={noop}
        onStartChat={noop}
        onOpenPersonas={noop}
        onReload={noop}
      />,
    );
    expect(screen.getByTestId('team-loading-skeleton')).toBeInTheDocument();
    assertNoBannedEverydayCopy(row11.container);
    row11.unmount();

    const onStartChat = vi.fn();
    const row12 = render(
      <TeamScreen
        client={client}
        groups={[]}
        loading={false}
        loadError={null}
        onSelectTask={noop}
        onClearSelectedTask={noop}
        onOpenChat={noop}
        onStartChat={onStartChat}
        onOpenPersonas={noop}
        onReload={noop}
      />,
    );
    expect(screen.getByText('Nobody is working right now')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Start a chat' }));
    expect(onStartChat).toHaveBeenCalledTimes(1);
    assertNoBannedEverydayCopy(row12.container);
    row12.unmount();

    const onReloadFailed = vi.fn();
    const row13 = render(
      <TeamScreen
        client={client}
        groups={[]}
        loading={false}
        loadError="network down"
        onSelectTask={noop}
        onClearSelectedTask={noop}
        onOpenChat={noop}
        onStartChat={noop}
        onOpenPersonas={noop}
        onReload={onReloadFailed}
      />,
    );
    expect(screen.getByText("Couldn't load the work")).toBeInTheDocument();
    expect(screen.getByText(/The work itself is not affected/i)).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
    expect(onReloadFailed).toHaveBeenCalledTimes(1);
    assertNoBannedEverydayCopy(row13.container);
    row13.unmount();

    const onReloadOffline = vi.fn();
    const row14 = render(
      <TeamScreen
        client={client}
        groups={[makeGroup()]}
        loading={false}
        loadError={null}
        disconnected
        lastUpdatedAt="2026-12-26T09:20:00Z"
        onSelectTask={noop}
        onClearSelectedTask={noop}
        onOpenChat={noop}
        onStartChat={noop}
        onOpenPersonas={noop}
        onReload={onReloadOffline}
      />,
    );
    expect(screen.getByTestId('team-offline-banner')).toHaveTextContent("Can't reach Aura");
    expect(screen.getByTestId('team-offline-banner')).toHaveTextContent(/Last updated \d{2}:\d{2}/);
    expect(screen.getByText('Email and contract check')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
    expect(onReloadOffline).toHaveBeenCalledTimes(1);
    assertNoBannedEverydayCopy(row14.container);
    row14.unmount();
  });

  it('supports TeamScreen Stop everything, Personas link, synthetic child:<id> stop, and TeamTaskDetail follow-up Steer/Interrupt + worktree actions', async () => {
    const ops: Array<{ path: string; body: unknown }> = [];
    const group = makeGroup({
      id: 'sg-detail',
      state: 'working',
      tasks: [
        makeTask({
          position: 1,
          title: 'Make the photo page faster',
          state: 'running',
          persona: { id: 'engineer', name: 'Engineer', is_builtin: false },
          child_id: 'ch-eng-1',
          changes: { state: 'ready', branch: 'aura/child/ch-eng-1', files: 3 },
        }),
      ],
      check: { state: 'approved', summary: 'Checked all 3 files', findings: [] },
    });
    const synthGroup = makeGroup({
      id: 'child:ch-solo',
      state: 'working',
      max_cost_micros: 0,
      tasks: [
        makeTask({
          position: 1,
          title: 'Quick lookup',
          state: 'running',
          persona: { id: 'main', name: 'Main', is_builtin: true },
          child_id: 'ch-solo',
        }),
      ],
    });

    const bridge = new MockRuntimeBridge((path, method, body) => {
      if (method === 'POST') ops.push({ path, body });
      if (path.startsWith('/v1/app/team/tasks/ch-eng-1')) {
        return {
          group_id: 'sg-detail',
          task: group.tasks[0],
          asked: 'Speed up photo loading without hurting image quality.',
          output: 'Reduced image size from 6 MB to 320 KB.',
          events: [
            {
              sequence: 1,
              kind: 'tool',
              tool_name: 'read_file',
              summary: 'Measured the photo page',
              created_at: '2026-12-26T09:01:00Z',
            },
          ],
        };
      }
      if (path.endsWith('/preview')) {
        return {
          operation_id: 'children.merge',
          request_digest: 'a'.repeat(64),
          preview_digest: 'b'.repeat(64),
          lines: ['Apply changes'],
          empty: false,
          unlock_required: false,
          risk: 'destructive',
          summary: 'Merge',
          input: (body as { input?: unknown })?.input,
        };
      }
      return { ok: true, lines: [] };
    });
    const client = new AuraWorkspaceClient(bridge);
    const onOpenPersonas = vi.fn();
    const onInspectDiff = vi.fn();
    const onOpenChat = vi.fn();

    const teamView = render(
      <TeamScreen
        client={client}
        groups={[group, synthGroup]}
        loading={false}
        loadError={null}
        onSelectTask={vi.fn()}
        onClearSelectedTask={vi.fn()}
        onOpenChat={onOpenChat}
        onStartChat={vi.fn()}
        onOpenPersonas={onOpenPersonas}
        onReload={vi.fn()}
      />,
    );

    fireEvent.click(screen.getByRole('tab', { name: 'Personas' }));
    expect(onOpenPersonas).toHaveBeenCalledTimes(1);

    fireEvent.click(screen.getByTestId('work-card-stop-child:ch-solo'));
    await waitFor(() =>
      expect(ops).toContainEqual(
        expect.objectContaining({
          path: '/v1/app/operations/staff.cancel',
          body: expect.objectContaining({ input: { child_id: 'ch-solo' } }),
        }),
      ),
    );

    fireEvent.click(screen.getByTestId('team-stop-everything'));
    await waitFor(() =>
      expect(ops).toContainEqual(
        expect.objectContaining({
          path: '/v1/app/operations/staff.cancel',
          body: expect.objectContaining({ input: { all: true, everywhere: true } }),
        }),
      ),
    );
    assertNoBannedEverydayCopy(teamView.container);
    teamView.unmount();

    const detailView = render(
      <TeamTaskDetail
        groupId="sg-detail"
        position={1}
        groups={[group]}
        client={client}
        onBack={vi.fn()}
        onOpenChat={onOpenChat}
        onInspectWorktreeDiff={onInspectDiff}
      />,
    );

    await waitFor(() => {
      expect(screen.getByText('Speed up photo loading without hurting image quality.')).toBeInTheDocument();
    });
    expect(screen.getByText('What it is doing')).toBeInTheDocument();
    expect(screen.getByText('Measured the photo page')).toBeInTheDocument();
    expect(screen.getByText('Reduced image size from 6 MB to 320 KB.')).toBeInTheDocument();
    expect(screen.getByText('What Aura asked for')).toBeInTheDocument();
    expect(screen.getByTestId('team-detail-check-banner')).toHaveTextContent('Checked all 3 files');
    assertNoBannedEverydayCopy(detailView.container);

    const input = screen.getByPlaceholderText('Tell Engineer something');
    fireEvent.change(input, { target: { value: 'Also test mobile width' } });
    fireEvent.click(screen.getByTestId('team-followup-send'));
    await waitFor(() =>
      expect(ops).toContainEqual(
        expect.objectContaining({
          path: '/v1/app/operations/staff.message',
          body: expect.objectContaining({
            input: {
              child_id: 'ch-eng-1',
              message: 'Also test mobile width',
              interrupt: false,
              background: true,
            },
          }),
        }),
      ),
    );

    const menuBtn = screen.getByTestId('team-followup-menu-btn');
    expect(menuBtn).toHaveAttribute('aria-haspopup', 'menu');
    expect(menuBtn).toHaveAttribute('aria-expanded', 'false');
    fireEvent.click(menuBtn);
    expect(menuBtn).toHaveAttribute('aria-expanded', 'true');
    expect(screen.getByText('Send next')).toBeInTheDocument();
    expect(screen.getByText('Interrupt now')).toBeInTheDocument();
    assertNoBannedEverydayCopy(detailView.container);

    fireEvent.keyDown(document, { key: 'Escape' });
    expect(screen.queryByTestId('team-followup-menu')).not.toBeInTheDocument();

    fireEvent.change(input, { target: { value: 'Stop and switch to WebP' } });
    fireEvent.click(menuBtn);
    fireEvent.click(screen.getByTestId('team-followup-interrupt-option'));
    await waitFor(() =>
      expect(ops).toContainEqual(
        expect.objectContaining({
          path: '/v1/app/operations/staff.message',
          body: expect.objectContaining({
            input: {
              child_id: 'ch-eng-1',
              message: 'Stop and switch to WebP',
              interrupt: true,
              background: true,
            },
          }),
        }),
      ),
    );
    expect(screen.getByTestId('team-followup-send')).toHaveTextContent('Send');

    fireEvent.click(screen.getByTestId('team-detail-diff'));
    expect(onInspectDiff).toHaveBeenCalledWith('aura/child/ch-eng-1', 'main/app/sess-1');

    fireEvent.change(screen.getByLabelText('Merge strategy'), { target: { value: 'cherry-pick' } });
    fireEvent.click(screen.getByTestId('team-detail-merge'));
    await waitFor(() =>
      expect(ops).toContainEqual(
        expect.objectContaining({
          path: '/v1/app/operations/children.merge',
          body: expect.objectContaining({
            input: { id: 'ch-eng-1', strategy: 'cherry-pick', cleanup: true },
          }),
        }),
      ),
    );

    fireEvent.click(screen.getByTestId('team-detail-open-chat'));
    expect(onOpenChat).toHaveBeenCalledWith('main/app/sess-1');
  });

  it('renders OtherChatNotice with Review for limits, suppresses when activeSessionId is empty, and stays free of banned terms', () => {
    const sessions: SessionListItem[] = [
      {
        id: 's-other',
        agent_id: 'main',
        origin: 'app',
        title: 'Client contract',
        created_at: '2026-12-26T09:00:00Z',
        updated_at: '2026-12-26T09:05:00Z',
        delivery_mode: 'queue',
      },
    ];
    const waiting = makeGroup({
      id: 'sg-notice',
      session_id: 's-other',
      session_title: '',
      state: 'paused_limit',
      needs_you: true,
      max_cost_micros: 2000000,
    });
    const onJump = vi.fn();

    const emptyActive = render(
      <OtherChatNotice
        groups={[waiting]}
        activeSessionId=""
        sessions={sessions}
        onJumpToChat={onJump}
      />,
    );
    expect(screen.queryByTestId('other-chat-notice')).not.toBeInTheDocument();
    emptyActive.unmount();

    const view = render(
      <OtherChatNotice
        groups={[waiting]}
        activeSessionId="s-active"
        sessions={sessions}
        onJumpToChat={onJump}
      />,
    );
    expect(screen.getByTestId('other-chat-notice')).toHaveTextContent('Paused at $2.00');
    expect(screen.getByTestId('other-chat-notice')).toHaveTextContent('In Client contract');
    expect(screen.getByTestId('other-chat-answer-btn')).toHaveTextContent('Review');
    fireEvent.click(screen.getByTestId('other-chat-answer-btn'));
    expect(onJump).toHaveBeenCalledWith('s-other', 'sg-notice');
    assertNoBannedEverydayCopy(view.container);
  });

  it('prevents 404 anchor fetch storms, suppresses paired delegate tool pills, keeps /staff retry output visible, and prunes groups on session.deleted', async () => {
    const sessionId = 'main/app/sess-reg';
    window.history.replaceState({}, '', `/chat/${encodeURIComponent(sessionId)}`);
    let missingFetchCount = 0;

    const liveGroup = makeGroup({
      id: 'sg-paired-1',
      session_id: sessionId,
      title: 'Paired job',
      state: 'working',
      updated_at: '2026-12-26T09:15:00Z',
    });

    const bridge = new MockRuntimeBridge(
      baseAppRoutes((path) => {
        if (path.startsWith('/v1/app/sessions?')) {
          return {
            sessions: [
              {
                id: sessionId,
                agent_id: 'main',
                origin: 'app',
                title: 'Regression Chat',
                created_at: '2026-12-26T09:00:00Z',
                updated_at: '2026-12-26T09:05:00Z',
                delivery_mode: 'queue',
              },
            ],
          };
        }
        if (path.includes('/events')) {
          return {
            session_id: sessionId,
            latest_seq: 4,
            events: [
              {
                ID: 'e1',
                Sequence: 1,
                Author: 'aura',
                Kind: 'turn.message',
                Payload: {
                  content: {
                    role: 'model',
                    parts: [{ functionCall: { id: 'fc-del', name: 'aura_staff_delegate', args: { task: 'x' } } }],
                  },
                },
              },
              {
                ID: 'e2',
                Sequence: 2,
                Author: 'user',
                Kind: 'turn.message',
                Payload: {
                  content: {
                    role: 'user',
                    parts: [
                      {
                        functionResponse: {
                          id: 'fc-del',
                          name: 'aura_staff_delegate',
                          response: { group_id: liveGroup.id },
                        },
                      },
                    ],
                  },
                },
              },
              {
                ID: 'e3',
                Sequence: 3,
                Author: 'user',
                Kind: 'turn.message',
                Payload: {
                  content: {
                    role: 'user',
                    parts: [
                      {
                        functionResponse: {
                          id: 'fc-old-pruned',
                          name: 'aura_staff_delegate',
                          response: { group_id: 'sg-pruned-404' },
                        },
                      },
                    ],
                  },
                },
              },
            ],
          };
        }
        if (path === '/v1/app/team/groups/sg-pruned-404') {
          missingFetchCount += 1;
          return new AuraApiError(404, 'not_found', 'team group not found');
        }
        if (path.startsWith('/v1/app/team/groups?')) {
          return { generated_at: '2026-12-26T09:15:00Z', groups: [liveGroup] };
        }
        return undefined;
      }),
    );

    render(<App initialClient={new AuraWorkspaceClient(bridge)} />);

    await waitFor(() => {
      expect(screen.getByTestId(`team-work-card-${liveGroup.id}`)).toBeInTheDocument();
      expect(missingFetchCount).toBe(1);
    });
    expect(screen.queryByTestId('tool-activity-group')).not.toBeInTheDocument();

    await bridge.subscribed;
    act(() => {
      bridge.emitFrame({
        ws_seq: 30,
        stream: 'chat',
        type: 'model.delta',
        session_id: sessionId,
        turn_id: 't-stream',
        payload: { delta: 'chunk 1 ' },
      });
      bridge.emitFrame({
        ws_seq: 31,
        stream: 'chat',
        type: 'model.delta',
        session_id: sessionId,
        turn_id: 't-stream',
        payload: { delta: 'chunk 2' },
      });
      bridge.emitFrame({
        ws_seq: 32,
        stream: 'chat',
        type: 'command.result',
        session_id: sessionId,
        payload: {
          command_id: 'cmd-retry-1',
          operation_id: 'staff.retry',
          lines: ['Retried group sg-paired-1 (round 2)'],
          data: { group_id: liveGroup.id, round: 2 },
        },
      });
    });

    await waitFor(() => {
      expect(screen.getByText('Retried group sg-paired-1 (round 2)')).toBeInTheDocument();
    });
    expect(missingFetchCount).toBe(1);

    act(() => {
      bridge.emitFrame({
        ws_seq: 33,
        stream: 'chat',
        type: 'session.deleted',
        session_id: sessionId,
        payload: { deleted_session_ids: [sessionId] },
      });
    });
    await waitFor(() => {
      expect(screen.queryByTestId(`team-work-card-${liveGroup.id}`)).not.toBeInTheDocument();
    });
  });

  it('blocks double-submit on staff.extend, sanitizes raw backend action errors, falls back to children.cancel when staff is unavailable, and scopes chat-drawer Stop all', async () => {
    let resolveExtend: (() => void) | null = null;
    const ops: Array<{ path: string; body: unknown }> = [];

    const bridge = new MockRuntimeBridge((path, method, body) => {
      if (method === 'POST') {
        ops.push({ path, body });
      }
      if (path === '/v1/app/operations/staff.extend') {
        return new Promise((resolve) => {
          resolveExtend = () => resolve({ ok: true, lines: [] });
        });
      }
      if (path === '/v1/app/operations/staff.retry') {
        return new AuraApiError(500, 'internal', 'only owner principals may steer delegations in child_run worktree');
      }
      if (path === '/v1/app/operations/staff.cancel') {
        const inp = (body as { input?: { child_id?: string } })?.input;
        if (inp?.child_id === 'ch-fallback') {
          return new AuraApiError(503, 'staff_unavailable', 'staff service is unavailable');
        }
      }
      return { ok: true, lines: [] };
    });
    const client = new AuraWorkspaceClient(bridge);

    const limitGroup = makeGroup({
      id: 'sg-double',
      state: 'paused_limit',
      needs_you: true,
      counts: { total: 4, done: 2, failed: 0 },
      max_cost_micros: 2000000,
    });
    const limView = render(<WorkCard group={limitGroup} client={client} />);
    const extendBtn = screen.getByTestId('work-card-extend-sg-double');
    const finishBtn = screen.getByTestId('work-card-finish-sg-double');

    fireEvent.click(extendBtn);
    fireEvent.click(extendBtn);
    expect(finishBtn).toBeDisabled();
    expect(ops.filter((o) => o.path === '/v1/app/operations/staff.extend')).toHaveLength(1);
    act(() => {
      resolveExtend?.();
    });
    await waitFor(() => expect(finishBtn).not.toBeDisabled());
    limView.unmount();

    const failGroup = makeGroup({
      id: 'sg-err-sanitize',
      state: 'failed',
      counts: { total: 1, done: 0, failed: 1 },
    });
    const errView = render(<WorkCard group={failGroup} client={client} />);
    fireEvent.click(screen.getByTestId('work-card-retry-sg-err-sanitize'));
    await waitFor(() => {
      expect(screen.getByRole('alert')).toHaveTextContent('Something went wrong. Try again.');
    });
    expect(screen.getByTestId('team-technical-details')).toHaveTextContent('child_run worktree');
    assertNoBannedEverydayCopy(errView.container);
    errView.unmount();

    const synthGroup = makeGroup({
      id: 'child:ch-fallback',
      state: 'working',
      tasks: [makeTask({ child_id: 'ch-fallback', state: 'running', private: true, preview: '' })],
    });
    const synthView = render(<WorkCard group={synthGroup} client={client} />);
    expect(screen.queryByRole('button', { name: 'Read' })).not.toBeInTheDocument();
    fireEvent.click(screen.getByTestId('work-card-stop-child:ch-fallback'));
    await waitFor(() =>
      expect(ops).toContainEqual(
        expect.objectContaining({
          path: '/v1/app/operations/children.cancel',
          body: expect.objectContaining({ input: { id: 'ch-fallback' } }),
        }),
      ),
    );
    synthView.unmount();

    const scopedView = render(
      <TeamScreen
        client={client}
        groups={[makeGroup({ id: 'sg-s1', session_id: 'sess-scoped', state: 'working' })]}
        loading={false}
        loadError="refresh failed"
        sessionFilterId="sess-scoped"
        onSelectTask={vi.fn()}
        onClearSelectedTask={vi.fn()}
        onOpenChat={vi.fn()}
        onStartChat={vi.fn()}
        onOpenPersonas={vi.fn()}
        onReload={vi.fn()}
      />,
    );
    expect(screen.getByTestId('team-reload-error')).toBeInTheDocument();
    expect(screen.getByTestId('team-stop-everything')).toHaveTextContent('Stop all in this chat');
    fireEvent.click(screen.getByTestId('team-stop-everything'));
    await waitFor(() =>
      expect(ops).toContainEqual({
        path: '/v1/app/operations/staff.cancel',
        body: { input: { all: true }, session_id: 'sess-scoped' },
      }),
    );
    assertNoBannedEverydayCopy(scopedView.container);
    scopedView.unmount();
  });

  it('fetches deep-linked TeamTaskDetail once, shows check verdict without worktree, surfaces detail load errors, and labels waiting group stop as Stop job', async () => {
    let groupFetches = 0;
    let detailFetches = 0;
    let failDetail = true;

    const deepGroup = makeGroup({
      id: 'sg-deep',
      state: 'working',
      tasks: [
        makeTask({
          position: 1,
          title: 'Queued step',
          state: 'waiting',
          child_id: '',
          changes: { state: 'none', branch: '', files: 0 },
        }),
        makeTask({
          position: 2,
          title: 'Running step',
          state: 'running',
          child_id: 'ch-deep-2',
          changes: { state: 'none', branch: '', files: 0 },
        }),
      ],
      check: { state: 'changes_requested', summary: 'Found a missing signature', findings: [] },
    });

    const bridge = new MockRuntimeBridge((path) => {
      if (path === '/v1/app/team/groups/sg-deep') {
        groupFetches += 1;
        return deepGroup;
      }
      if (path.startsWith('/v1/app/team/tasks/ch-deep-2')) {
        detailFetches += 1;
        if (failDetail) {
          return new AuraApiError(500, 'unavailable', 'raw staff backend down');
        }
        return {
          group_id: 'sg-deep',
          task: deepGroup.tasks[1],
          asked: 'Check contract signature',
          output: 'Signature missing on page 9',
          events: [],
        };
      }
      return {};
    });
    const client = new AuraWorkspaceClient(bridge);

    const view1 = render(
      <TeamTaskDetail
        groupId="sg-deep"
        position={1}
        groups={[]}
        client={client}
        onBack={vi.fn()}
        onOpenChat={vi.fn()}
      />,
    );
    await waitFor(() => expect(screen.getByText('Queued step')).toBeInTheDocument());
    expect(groupFetches).toBe(1);
    expect(screen.getByTestId('team-detail-stop')).toHaveTextContent('Stop job');
    expect(screen.getByTestId('team-detail-check-banner')).toHaveTextContent('Found a missing signature');
    assertNoBannedEverydayCopy(view1.container);
    view1.unmount();

    const view2 = render(
      <TeamTaskDetail
        groupId="sg-deep"
        position={2}
        groups={[deepGroup]}
        client={client}
        onBack={vi.fn()}
        onOpenChat={vi.fn()}
      />,
    );
    await waitFor(() => expect(screen.getByTestId('team-detail-load-error')).toBeInTheDocument());
    expect(detailFetches).toBe(1);
    assertNoBannedEverydayCopy(view2.container);

    failDetail = false;
    fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
    await waitFor(() => expect(screen.getByText('Signature missing on page 9')).toBeInTheDocument());
    expect(detailFetches).toBe(2);
    view2.unmount();
  });

  it('does not snap scroll to bottom when highlightedTeamGroupId clears or streaming continues after a jump', () => {
    const origScrollTo = HTMLElement.prototype.scrollTo;
    const scrollToSpy = vi.fn();
    HTMLElement.prototype.scrollTo = scrollToSpy;
    try {
      const bridge = new MockRuntimeBridge(() => ({}));
      const client = new AuraWorkspaceClient(bridge);
      const group = makeGroup({ id: 'sg-jump', session_id: 'sess-jump' });
      const baseProps = {
        sessionId: 'sess-jump',
        sessionTitle: 'Jump target',
        personaName: 'Aura',
        turnActive: false,
        deliveryMode: 'queue' as const,
        catalog: { commands: [], groups: [] },
        projects: [],
        activeProject: null,
        nodeTargets: [],
        onChangeProject: vi.fn(),
        onOpenNewProject: vi.fn(),
        onCheckNode: vi.fn(),
        approvals: [],
        clarifications: [],
        talkOpen: false,
        talkTranscripts: [],
        inboundAudioFrame: null,
        transport: null,
        onChangeDeliveryMode: vi.fn().mockResolvedValue(undefined),
        onUploadAttachment: vi.fn(),
        onSubmit: vi.fn().mockResolvedValue(undefined),
        onCancelTurn: vi.fn().mockResolvedValue(undefined),
        onResolveApproval: vi.fn().mockResolvedValue(undefined),
        onAnswerClarification: vi.fn().mockResolvedValue(undefined),
        onOpenRewind: vi.fn(),
        onToggleTalk: vi.fn(),
        onCloseTalk: vi.fn(),
        client,
        teamGroups: [group],
      };
      const initialItems = [
        { id: 'tw-1', role: 'team_work' as const, content: '', teamGroupId: 'sg-jump' },
        { id: 'msg-1', role: 'assistant' as const, content: 'Working on it' },
      ];

      const view = render(
        <ChatWorkspace {...baseProps} items={initialItems} highlightedTeamGroupId="sg-jump" />,
      );
      expect(scrollToSpy).not.toHaveBeenCalled();

      view.rerender(
        <ChatWorkspace {...baseProps} items={initialItems} highlightedTeamGroupId={null} />,
      );
      expect(scrollToSpy).not.toHaveBeenCalled();

      view.rerender(
        <ChatWorkspace
          {...baseProps}
          turnActive
          items={[
            initialItems[0],
            { id: 'msg-1', role: 'assistant' as const, content: 'Working on it... more tokens' },
          ]}
          highlightedTeamGroupId={null}
        />,
      );
      expect(scrollToSpy).not.toHaveBeenCalled();

      view.rerender(
        <ChatWorkspace
          {...baseProps}
          sessionId="sess-other"
          items={[{ id: 'msg-2', role: 'assistant' as const, content: 'Other chat' }]}
          highlightedTeamGroupId={null}
        />,
      );
      expect(scrollToSpy).toHaveBeenCalled();
      view.unmount();
    } finally {
      HTMLElement.prototype.scrollTo = origScrollTo;
    }
  });

  it('filters Finished today in owner timezone, folds to 5 with Show all / Show fewer, keeps Needs you and Working unfolded, handles live updates, unmount reset, and midnight rollover', () => {
    vi.useFakeTimers();
    try {
      vi.setSystemTime(new Date('2026-12-27T01:00:00Z'));

      expect(resolveOwnerTimeZone('Asia/Jakarta')).toBe('Asia/Jakarta');
      expect(resolveOwnerTimeZone('Mars/Olympus')).toBeUndefined();
      expect(resolveOwnerTimeZone('')).toBeUndefined();

      const dstFallBackMs = msUntilNextOwnerMidnight(
        Date.parse('2026-11-01T04:01:00Z'),
        'America/New_York',
      );
      expect(dstFallBackMs).toBeGreaterThan(24 * 3_600_000);
      expect(dstFallBackMs).toBeLessThanOrEqual(25 * 3_600_000);

      const bridge = new MockRuntimeBridge(() => ({}));
      const client = new AuraWorkspaceClient(bridge);
      const noop = vi.fn();

      const makeFinishedGroup = (idx: number, completedAt: string, updatedAt = completedAt) =>
        makeGroup({
          id: `sg-fin-${idx}`,
          session_id: `main/app/sess-fin-${idx}`,
          session_title: `Chat ${idx}`,
          title: `Finished job ${idx}`,
          state: 'done',
          needs_you: false,
          counts: { total: 1, done: 1, failed: 0 },
          tasks: [
            makeTask({
              position: 1,
              title: `Finished task ${idx}`,
              state: 'done',
              child_id: `ch-fin-${idx}`,
              completed_at: completedAt,
            }),
          ],
          created_at: completedAt,
          updated_at: updatedAt,
          completed_at: completedAt,
        });

      const fiveToday = Array.from({ length: 5 }, (_, i) =>
        makeFinishedGroup(i + 1, `2026-12-26T${String(18 + i).padStart(2, '0')}:00:00Z`),
      );
      const fiveView = render(
        <TeamScreen
          client={client}
          groups={fiveToday}
          loading={false}
          loadError={null}
          ownerTimezone="Asia/Jakarta"
          onSelectTask={noop}
          onClearSelectedTask={noop}
          onOpenChat={noop}
          onStartChat={noop}
          onOpenPersonas={noop}
          onReload={noop}
        />,
      );
      const fiveSection = screen.getByTestId('team-section-finished');
      expect(fiveSection).toHaveTextContent('Finished today');
      expect(fiveSection.querySelectorAll('[data-testid^="team-work-card-"]')).toHaveLength(5);
      expect(screen.queryByTestId('team-finished-toggle')).not.toBeInTheDocument();
      assertNoBannedEverydayCopy(fiveView.container);
      fiveView.unmount();

      const twelveToday = Array.from({ length: 12 }, (_, i) => {
        const minute = String(i * 4).padStart(2, '0');
        return makeFinishedGroup(i + 1, `2026-12-26T20:${minute}:00Z`);
      });
      const yesterdayInJakarta = makeFinishedGroup(99, '2026-12-26T16:30:00Z');
      const fallbackUpdatedOnly = makeGroup({
        id: 'sg-fin-fallback',
        title: 'Fallback updated job',
        state: 'done',
        needs_you: false,
        counts: { total: 1, done: 1, failed: 0 },
        tasks: [makeTask({ position: 1, state: 'done', completed_at: null })],
        updated_at: '2026-12-26T16:45:00Z',
        completed_at: null,
      });
      expect(isTeamGroupFinishedToday(yesterdayInJakarta, 'Asia/Jakarta', Date.now())).toBe(false);
      expect(isTeamGroupFinishedToday(fallbackUpdatedOnly, 'Asia/Jakarta', Date.now())).toBe(false);
      expect(
        isTeamGroupFinishedToday(
          makeFinishedGroup(101, '2026-12-27T04:30:00Z'),
          'America/New_York',
          Date.parse('2026-12-27T06:00:00Z'),
        ),
      ).toBe(false);
      expect(
        isTeamGroupFinishedToday(
          makeFinishedGroup(102, '2026-12-27T05:05:00Z'),
          'America/New_York',
          Date.parse('2026-12-27T06:00:00Z'),
        ),
      ).toBe(true);

      const twelveView = render(
        <TeamScreen
          client={client}
          groups={[...twelveToday, yesterdayInJakarta, fallbackUpdatedOnly]}
          loading={false}
          loadError={null}
          ownerTimezone="Asia/Jakarta"
          onSelectTask={noop}
          onClearSelectedTask={noop}
          onOpenChat={noop}
          onStartChat={noop}
          onOpenPersonas={noop}
          onReload={noop}
        />,
      );
      const finishedSection = screen.getByTestId('team-section-finished');
      const collapsedCards = Array.from(
        finishedSection.querySelectorAll('[data-testid^="team-work-card-"]'),
      ).map((el) => el.getAttribute('data-testid'));
      expect(collapsedCards).toEqual([
        'team-work-card-sg-fin-12',
        'team-work-card-sg-fin-11',
        'team-work-card-sg-fin-10',
        'team-work-card-sg-fin-9',
        'team-work-card-sg-fin-8',
      ]);
      expect(screen.queryByTestId('team-work-card-sg-fin-99')).not.toBeInTheDocument();
      const toggleBtn = screen.getByTestId('team-finished-toggle');
      expect(toggleBtn).toHaveTextContent('Show all 12');
      expect(toggleBtn).toHaveAttribute('aria-expanded', 'false');
      assertNoBannedEverydayCopy(twelveView.container);

      const liveThirteenth = makeFinishedGroup(13, '2026-12-27T00:55:00Z');
      twelveView.rerender(
        <TeamScreen
          client={client}
          groups={[...twelveToday, liveThirteenth, yesterdayInJakarta]}
          loading={false}
          loadError={null}
          ownerTimezone="Asia/Jakarta"
          onSelectTask={noop}
          onClearSelectedTask={noop}
          onOpenChat={noop}
          onStartChat={noop}
          onOpenPersonas={noop}
          onReload={noop}
        />,
      );
      const afterLiveCollapsed = Array.from(
        screen.getByTestId('team-section-finished').querySelectorAll('[data-testid^="team-work-card-"]'),
      ).map((el) => el.getAttribute('data-testid'));
      expect(afterLiveCollapsed).toEqual([
        'team-work-card-sg-fin-13',
        'team-work-card-sg-fin-12',
        'team-work-card-sg-fin-11',
        'team-work-card-sg-fin-10',
        'team-work-card-sg-fin-9',
      ]);
      expect(screen.getByTestId('team-finished-toggle')).toHaveTextContent('Show all 13');

      fireEvent.click(screen.getByTestId('team-finished-toggle'));
      expect(
        screen.getByTestId('team-section-finished').querySelectorAll('[data-testid^="team-work-card-"]'),
      ).toHaveLength(13);
      expect(screen.getByTestId('team-finished-toggle')).toHaveTextContent('Show fewer');
      expect(screen.getByTestId('team-finished-toggle')).toHaveAttribute('aria-expanded', 'true');
      assertNoBannedEverydayCopy(twelveView.container);

      const liveFourteenth = makeFinishedGroup(14, '2026-12-27T00:59:00Z');
      twelveView.rerender(
        <TeamScreen
          client={client}
          groups={[...twelveToday, liveThirteenth, liveFourteenth]}
          loading={false}
          loadError={null}
          ownerTimezone="Asia/Jakarta"
          onSelectTask={noop}
          onClearSelectedTask={noop}
          onOpenChat={noop}
          onStartChat={noop}
          onOpenPersonas={noop}
          onReload={noop}
        />,
      );
      const afterLiveExpanded = Array.from(
        screen.getByTestId('team-section-finished').querySelectorAll('[data-testid^="team-work-card-"]'),
      ).map((el) => el.getAttribute('data-testid'));
      expect(afterLiveExpanded).toHaveLength(14);
      expect(afterLiveExpanded[0]).toBe('team-work-card-sg-fin-14');
      expect(screen.getByTestId('team-finished-toggle')).toHaveTextContent('Show fewer');

      fireEvent.click(screen.getByTestId('team-finished-toggle'));
      expect(
        screen.getByTestId('team-section-finished').querySelectorAll('[data-testid^="team-work-card-"]'),
      ).toHaveLength(5);
      expect(screen.getByTestId('team-finished-toggle')).toHaveTextContent('Show all 14');
      expect(screen.getByTestId('team-finished-toggle')).toHaveAttribute('aria-expanded', 'false');

      fireEvent.click(screen.getByTestId('team-finished-toggle'));
      expect(screen.getByTestId('team-finished-toggle')).toHaveAttribute('aria-expanded', 'true');
      twelveView.unmount();

      const remountedView = render(
        <TeamScreen
          client={client}
          groups={[...twelveToday, liveThirteenth, liveFourteenth]}
          loading={false}
          loadError={null}
          ownerTimezone="Asia/Jakarta"
          onSelectTask={noop}
          onClearSelectedTask={noop}
          onOpenChat={noop}
          onStartChat={noop}
          onOpenPersonas={noop}
          onReload={noop}
        />,
      );
      expect(
        screen.getByTestId('team-section-finished').querySelectorAll('[data-testid^="team-work-card-"]'),
      ).toHaveLength(5);
      expect(screen.getByTestId('team-finished-toggle')).toHaveTextContent('Show all 14');
      expect(screen.getByTestId('team-finished-toggle')).toHaveAttribute('aria-expanded', 'false');
      remountedView.unmount();

      const cappedView = render(
        <TeamScreen
          client={client}
          groups={twelveToday}
          loading={false}
          loadError={null}
          ownerTimezone="Asia/Jakarta"
          recentCapped
          onSelectTask={noop}
          onClearSelectedTask={noop}
          onOpenChat={noop}
          onStartChat={noop}
          onOpenPersonas={noop}
          onReload={noop}
        />,
      );
      expect(screen.getByTestId('team-finished-toggle')).toHaveTextContent(/^Show all$/);
      expect(screen.getByTestId('team-finished-toggle')).toHaveAttribute('aria-expanded', 'false');
      assertNoBannedEverydayCopy(cappedView.container);
      cappedView.unmount();

      const onlyYesterdayView = render(
        <TeamScreen
          client={client}
          groups={[yesterdayInJakarta]}
          loading={false}
          loadError={null}
          ownerTimezone="Asia/Jakarta"
          onSelectTask={noop}
          onClearSelectedTask={noop}
          onOpenChat={noop}
          onStartChat={noop}
          onOpenPersonas={noop}
          onReload={noop}
        />,
      );
      expect(screen.queryByTestId('team-section-finished')).not.toBeInTheDocument();
      expect(screen.getByTestId('team-empty-state')).toHaveTextContent('Nobody is working right now');
      onlyYesterdayView.unmount();

      const eightNeedsYou = Array.from({ length: 8 }, (_, i) =>
        makeGroup({
          id: `sg-ny-${i + 1}`,
          title: `Needs you job ${i + 1}`,
          state: 'paused_limit',
          needs_you: true,
          updated_at: `2026-12-20T0${i}:00:00Z`,
          tasks: [makeTask({ position: 1, state: 'paused', child_id: `ch-ny-${i + 1}` })],
        }),
      );
      const eightWorking = Array.from({ length: 8 }, (_, i) =>
        makeGroup({
          id: `sg-wk-${i + 1}`,
          title: `Working job ${i + 1}`,
          state: 'working',
          needs_you: false,
          updated_at: `2026-12-21T0${i}:00:00Z`,
          tasks: [makeTask({ position: 1, state: 'running', child_id: `ch-wk-${i + 1}` })],
        }),
      );
      const activeView = render(
        <TeamScreen
          client={client}
          groups={[...eightNeedsYou, ...eightWorking]}
          loading={false}
          loadError={null}
          ownerTimezone="Asia/Jakarta"
          onSelectTask={noop}
          onClearSelectedTask={noop}
          onOpenChat={noop}
          onStartChat={noop}
          onOpenPersonas={noop}
          onReload={noop}
        />,
      );
      expect(
        screen.getByTestId('team-section-needs-you').querySelectorAll('[data-testid^="team-work-card-"]'),
      ).toHaveLength(8);
      expect(
        screen.getByTestId('team-section-working').querySelectorAll('[data-testid^="team-work-card-"]'),
      ).toHaveLength(8);
      expect(screen.queryByTestId('team-section-finished')).not.toBeInTheDocument();
      assertNoBannedEverydayCopy(activeView.container);
      activeView.unmount();

      vi.setSystemTime(new Date('2026-12-26T16:59:55Z'));
      const lateNightJob = makeFinishedGroup(77, '2026-12-26T16:00:00Z');
      const midnightView = render(
        <TeamScreen
          client={client}
          groups={[lateNightJob]}
          loading={false}
          loadError={null}
          ownerTimezone="Asia/Jakarta"
          onSelectTask={noop}
          onClearSelectedTask={noop}
          onOpenChat={noop}
          onStartChat={noop}
          onOpenPersonas={noop}
          onReload={noop}
        />,
      );
      expect(screen.getByTestId('team-work-card-sg-fin-77')).toBeInTheDocument();
      act(() => {
        vi.advanceTimersByTime(10_000);
      });
      expect(screen.queryByTestId('team-section-finished')).not.toBeInTheDocument();
      expect(screen.getByTestId('team-empty-state')).toBeInTheDocument();
      midnightView.unmount();
    } finally {
      vi.useRealTimers();
    }
  });

  it('fetches view=active and view=recent&limit=100 on /team, resolves owner.timezone from config, and omits the count on Show all when 100 recent groups return', async () => {
    vi.useFakeTimers({ toFake: ['Date'] });
    try {
      vi.setSystemTime(new Date('2026-12-27T01:00:00Z'));
      window.history.replaceState({}, '', '/team');

      const seenTeamQueries: string[] = [];
      const activeGroup = makeGroup({
        id: 'sg-active-live',
        title: 'Active research',
        state: 'working',
        needs_you: false,
        updated_at: '2026-12-20T09:00:00Z',
      });
      const recentGroups: TeamGroup[] = [];
      for (let i = 0; i < 90; i += 1) {
        const hour = 17 + Math.floor((i * 4) / 60);
        const minute = (i * 4) % 60;
        const day = hour >= 24 ? '27' : '26';
        const hh = String(hour % 24).padStart(2, '0');
        const mm = String(minute).padStart(2, '0');
        const ts = `2026-12-${day}T${hh}:${mm}:00Z`;
        recentGroups.push(
          makeGroup({
            id: `sg-rec-today-${i + 1}`,
            title: `Today job ${i + 1}`,
            state: 'done',
            needs_you: false,
            counts: { total: 1, done: 1, failed: 0 },
            tasks: [makeTask({ position: 1, state: 'done', completed_at: ts })],
            updated_at: ts,
            completed_at: ts,
          }),
        );
      }
      for (let i = 0; i < 10; i += 1) {
        const ts = `2026-12-26T16:${String(10 + i).padStart(2, '0')}:00Z`;
        recentGroups.push(
          makeGroup({
            id: `sg-rec-yest-${i + 1}`,
            title: `Yesterday job ${i + 1}`,
            state: 'done',
            needs_you: false,
            counts: { total: 1, done: 1, failed: 0 },
            tasks: [makeTask({ position: 1, state: 'done', completed_at: ts })],
            updated_at: ts,
            completed_at: ts,
          }),
        );
      }

      const bridge = new MockRuntimeBridge(
        baseAppRoutes((path) => {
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
              config: { owner: { timezone: 'Asia/Jakarta' } },
              provenance: {},
            };
          }
          if (path.startsWith('/v1/app/team/groups?')) {
            seenTeamQueries.push(path);
            if (path.includes('view=active')) {
              return { generated_at: '2026-12-27T01:00:00Z', groups: [activeGroup] };
            }
            if (path.includes('view=recent')) {
              return { generated_at: '2026-12-27T01:00:00Z', groups: recentGroups };
            }
          }
          return undefined;
        }),
      );

      const view = render(<App initialClient={new AuraWorkspaceClient(bridge)} />);

      await waitFor(() => {
        expect(screen.getByTestId('team-finished-toggle')).toBeInTheDocument();
      });

      expect(seenTeamQueries).toContain('/v1/app/team/groups?view=active&limit=100');
      expect(seenTeamQueries).toContain('/v1/app/team/groups?view=recent&limit=100');
      expect(screen.getByTestId('team-work-card-sg-active-live')).toBeInTheDocument();
      expect(
        screen.getByTestId('team-section-finished').querySelectorAll('[data-testid^="team-work-card-"]'),
      ).toHaveLength(5);
      expect(screen.getByTestId('team-finished-toggle')).toHaveTextContent(/^Show all$/);
      expect(screen.getByTestId('team-finished-toggle')).toHaveAttribute('aria-expanded', 'false');
      expect(screen.queryByTestId('team-work-card-sg-rec-yest-1')).not.toBeInTheDocument();
      assertNoBannedEverydayCopy(view.container);
      view.unmount();
    } finally {
      vi.useRealTimers();
    }
  });

  it('resolves owner timezone from /v1/app/memory?limit=1 without hitting /v1/app/config when config_admin is absent, and falls back cleanly when empty', async () => {
    vi.useFakeTimers({ toFake: ['Date'] });
    try {
      vi.setSystemTime(new Date('2026-12-27T01:00:00Z'));
      window.history.replaceState({}, '', '/team');

      const seenPaths: string[] = [];
      const todayInJakarta = makeGroup({
        id: 'sg-mem-today',
        title: 'Jakarta today work',
        state: 'done',
        needs_you: false,
        counts: { total: 1, done: 1, failed: 0 },
        tasks: [makeTask({ position: 1, state: 'done', completed_at: '2026-12-26T18:00:00Z' })],
        updated_at: '2026-12-26T18:00:00Z',
        completed_at: '2026-12-26T18:00:00Z',
      });
      const yesterdayInJakarta = makeGroup({
        id: 'sg-mem-yest',
        title: 'Jakarta yesterday work',
        state: 'done',
        needs_you: false,
        counts: { total: 1, done: 1, failed: 0 },
        tasks: [makeTask({ position: 1, state: 'done', completed_at: '2026-12-26T16:30:00Z' })],
        updated_at: '2026-12-26T16:30:00Z',
        completed_at: '2026-12-26T16:30:00Z',
      });

      const bridge = new MockRuntimeBridge(
        baseAppRoutes((path) => {
          seenPaths.push(path);
          if (path === '/v1/app/web/me') {
            return {
              device_id: 'dev_chat_only',
              owner_id: 'owner_1',
              device_name: 'Owner Tablet',
              platform: 'web',
              capabilities: ['chat', 'approvals'],
              csrf_token: 'csrf_2',
            };
          }
          if (path === '/v1/app/memory?limit=1') {
            return {
              new: [],
              remembered: [],
              contradictions: [],
              about: { body: '', timezone: 'Asia/Jakarta', locked: false },
              collections: [],
              recall_window: 'all',
              memory_enabled: false,
            };
          }
          if (path.startsWith('/v1/app/team/groups?')) {
            if (path.includes('view=active')) {
              return { generated_at: '2026-12-27T01:00:00Z', groups: [] };
            }
            if (path.includes('view=recent')) {
              return {
                generated_at: '2026-12-27T01:00:00Z',
                groups: [todayInJakarta, yesterdayInJakarta],
              };
            }
          }
          return undefined;
        }),
      );

      const view = render(<App initialClient={new AuraWorkspaceClient(bridge)} />);

      await waitFor(() => {
        expect(seenPaths).toContain('/v1/app/memory?limit=1');
        expect(screen.getByTestId('team-work-card-sg-mem-today')).toBeInTheDocument();
        expect(screen.queryByTestId('team-work-card-sg-mem-yest')).not.toBeInTheDocument();
      });
      expect(seenPaths).not.toContain('/v1/app/config');
      view.unmount();

      const fallbackPaths: string[] = [];
      const fallbackBridge = new MockRuntimeBridge(
        baseAppRoutes((path) => {
          fallbackPaths.push(path);
          if (path === '/v1/app/web/me') {
            return {
              device_id: 'dev_chat_only_2',
              owner_id: 'owner_1',
              device_name: 'Owner Phone',
              platform: 'web',
              capabilities: ['chat'],
              csrf_token: 'csrf_3',
            };
          }
          if (path === '/v1/app/memory?limit=1') {
            return {
              new: [],
              remembered: [],
              contradictions: [],
              about: { body: '', timezone: '', locked: false },
              collections: [],
              recall_window: 'all',
              memory_enabled: false,
            };
          }
          if (path.startsWith('/v1/app/team/groups?')) {
            return { generated_at: '2026-12-27T01:00:00Z', groups: [] };
          }
          return undefined;
        }),
      );

      const fallbackView = render(<App initialClient={new AuraWorkspaceClient(fallbackBridge)} />);
      await waitFor(() => {
        expect(fallbackPaths).toContain('/v1/app/memory?limit=1');
        expect(screen.getByTestId('team-empty-state')).toBeInTheDocument();
      });
      expect(fallbackPaths).not.toContain('/v1/app/config');
      fallbackView.unmount();

      const detailClient = new AuraWorkspaceClient(new MockRuntimeBridge(() => ({})));
      const detailOffline = render(
        <TeamTaskDetail
          groupId={todayInJakarta.id}
          position={1}
          groups={[todayInJakarta]}
          client={detailClient}
          disconnected
          lastUpdatedAt="2026-12-26T18:05:00Z"
          ownerTimezone="Asia/Jakarta"
          onBack={vi.fn()}
          onOpenChat={vi.fn()}
        />,
      );
      expect(detailOffline.container).toHaveTextContent('01:05');
      detailOffline.unmount();
    } finally {
      vi.useRealTimers();
    }
  });
});
