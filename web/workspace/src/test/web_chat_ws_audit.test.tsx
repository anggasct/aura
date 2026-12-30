import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { App } from '../App';
import { AuraWorkspaceClient } from '../api/client';
import type { ClarificationItem, HubFrame } from '../api/types';
import { CommandCenterScreen } from '../features/agents/CommandCenterScreen';
import { Composer } from '../features/chat/Composer';
import { TalkAudioEngine } from '../platform/audio';
import { WebSocketRealtimeClient } from '../platform/ws';
import { MockRuntimeBridge } from './mockBridge';

function createBaseWorkspaceRoutes(overrides?: (path: string, method: string, body: unknown) => unknown) {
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

describe('Web Chat, Live WS, Clarifications, Commands, Command Center & Talk Mode Regressions', () => {
  afterEach(() => {
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
  });

  it('handles live turn.message, filters thought blocks, renders tool parts and turn.failed, clears background activeTurnSessionId, and deduplicates ev-seq IDs', async () => {
    window.history.replaceState({}, '', '/');
    const sessionA = 'main/app/session-a';
    const sessionB = 'main/app/session-b';
    const sessions = [
      {
        id: sessionA,
        agent_id: 'main',
        origin: 'app',
        title: 'Session Alpha',
        created_at: '2026-12-20T08:00:00Z',
        updated_at: '2026-12-20T08:01:00Z',
        delivery_mode: 'queue' as const,
      },
      {
        id: sessionB,
        agent_id: 'main',
        origin: 'app',
        title: 'Session Beta',
        created_at: '2026-12-20T08:00:00Z',
        updated_at: '2026-12-20T08:01:00Z',
        delivery_mode: 'queue' as const,
      },
    ];
    let sessionAEvents: Array<Record<string, unknown>> = [
      {
        ID: 'ev_1',
        SessionID: sessionA,
        Sequence: 1,
        Kind: 'turn.message',
        Author: 'assistant',
        Payload: {
          content: {
            role: 'model',
            parts: [
              { text: 'INTERNAL_HISTORY_THOUGHT', thought: true },
              { text: 'Visible history reply' },
              { functionCall: { id: 'fc_1', name: 'shell_exec', args: { cmd: 'ls -la' } } },
            ],
          },
        },
        CreatedAt: '2026-12-20T08:01:00Z',
      },
      {
        ID: 'ev_2',
        SessionID: sessionA,
        Sequence: 2,
        Kind: 'turn.message',
        Author: 'user',
        Payload: {
          content: {
            role: 'user',
            parts: [
              { functionResponse: { id: 'fc_1', name: 'shell_exec', response: { output: 'go.mod' } } },
            ],
          },
        },
        CreatedAt: '2026-12-20T08:01:05Z',
      },
    ];

    const bridge = new MockRuntimeBridge(
      createBaseWorkspaceRoutes((path, method) => {
        if (path.startsWith('/v1/app/sessions') && method === 'GET' && !path.includes('/events')) {
          return { sessions, has_more: false };
        }
        if (path.includes(encodeURIComponent(sessionA)) && path.includes('/events')) {
          return {
            session_id: sessionA,
            events: sessionAEvents,
            has_more_before: false,
            oldest_seq: 1,
            latest_seq: Number(sessionAEvents[sessionAEvents.length - 1]?.Sequence || 0),
          };
        }
        if (path.includes(encodeURIComponent(sessionB)) && path.includes('/events')) {
          return {
            session_id: sessionB,
            events: [],
            has_more_before: false,
            oldest_seq: 0,
            latest_seq: 0,
          };
        }
        if (path.endsWith('/messages') && method === 'POST') {
          return { kind: 'turn', turn_id: 'turn_live', session_id: sessionA, state: 'accepted' };
        }
        return undefined;
      }),
    );

    render(<App initialClient={new AuraWorkspaceClient(bridge)} />);

    await waitFor(() => expect(screen.getByText('Visible history reply')).toBeInTheDocument());
    await waitFor(() => expect(bridge.listeners).not.toBeNull());
    expect(screen.queryByText('INTERNAL_HISTORY_THOUGHT')).not.toBeInTheDocument();
    expect(screen.queryByText(/"cmd": "ls -la"/)).not.toBeInTheDocument();
    fireEvent.click(screen.getByTestId('tool-activity-toggle'));
    fireEvent.click(screen.getByTestId('tool-step-shell_exec').querySelector('button')!);
    expect(screen.getByText(/"cmd": "ls -la"/)).toBeInTheDocument();
    expect(screen.getByText('go.mod')).toBeInTheDocument();

    act(() => {
      bridge.emitFrame({
        ws_seq: 20,
        hub_epoch: 'ep-1',
        stream: 'chat',
        type: 'turn.message',
        session_id: sessionA,
        session_seq: 10,
        turn_id: 'turn_live',
        payload: {
          content: {
            role: 'model',
            parts: [
              { text: 'LIVE_SECRET_THOUGHT', thought: true },
              { text: 'Live WS assistant answer' },
              { functionCall: { id: 'fc_2', name: 'read_file', args: { path: 'main.go' } } },
            ],
          },
        },
      });
    });

    expect(screen.getByText('Live WS assistant answer')).toBeInTheDocument();
    expect(screen.queryByText('LIVE_SECRET_THOUGHT')).not.toBeInTheDocument();
    expect(screen.queryByText(/"path": "main.go"/)).not.toBeInTheDocument();
    const toggles = screen.getAllByTestId('tool-activity-toggle');
    fireEvent.click(toggles[toggles.length - 1]);
    fireEvent.click(screen.getByTestId('tool-step-read_file').querySelector('button')!);
    expect(screen.getByText(/"path": "main.go"/)).toBeInTheDocument();

    sessionAEvents = [
      ...sessionAEvents,
      {
        ID: 'ev_10',
        SessionID: sessionA,
        Sequence: 10,
        Kind: 'turn.message',
        Author: 'assistant',
        Payload: {
          content: {
            role: 'model',
            parts: [
              { text: 'Live WS assistant answer' },
              { functionCall: { id: 'fc_2', name: 'read_file', args: { path: 'main.go' } } },
            ],
          },
        },
        CreatedAt: '2026-12-20T08:02:00Z',
      },
    ];

    act(() => {
      bridge.emitFrame({
        ws_seq: 21,
        hub_epoch: 'ep-1',
        stream: 'system',
        type: 'sync.required',
      });
    });

    await waitFor(() =>
      expect(bridge.calls.some((c) => c.path.includes('after_seq=10'))).toBe(true),
    );
    expect(screen.getAllByText('Live WS assistant answer')).toHaveLength(1);

    act(() => {
      bridge.emitFrame({
        ws_seq: 22,
        hub_epoch: 'ep-1',
        stream: 'chat',
        type: 'turn.failed',
        session_id: sessionA,
        session_seq: 11,
        turn_id: 'turn_live',
        payload: { code: 'budget_exceeded', detail: 'Token budget reached' },
      });
    });

    expect(screen.getByText('Token budget reached (budget_exceeded)')).toBeInTheDocument();

    const input = screen.getByLabelText('Message Aura');
    fireEvent.change(input, { target: { value: 'Start background turn' } });
    fireEvent.click(screen.getByLabelText('Send message'));
    await waitFor(() => expect(screen.getByTestId('active-turn-controls')).toBeInTheDocument());

    fireEvent.click(within(screen.getByTestId(`session-item-${sessionB}`)).getByText('Session Beta'));
    await waitFor(() => expect(screen.queryByTestId('active-turn-controls')).not.toBeInTheDocument());

    act(() => {
      bridge.emitFrame({
        ws_seq: 23,
        hub_epoch: 'ep-1',
        stream: 'chat',
        type: 'turn.completed',
        session_id: sessionA,
        session_seq: 12,
        turn_id: 'turn_live',
        payload: {},
      });
    });

    fireEvent.click(within(screen.getByTestId(`session-item-${sessionA}`)).getByText('Session Alpha'));
    await waitFor(() => expect(screen.getByText('Visible history reply')).toBeInTheDocument());
    expect(screen.queryByTestId('active-turn-controls')).not.toBeInTheDocument();
  });

  it('renders durable clarification prompts, sends strict option/multi-select/free_text payloads, and retains non-terminal items', async () => {
    window.history.replaceState({}, '', '/');
    const sessionId = 'main/app/clar-session';
    const clar1: ClarificationItem = {
      kind: 'durable',
      token_id: 'clar_1',
      clarification_id: 'cid_1',
      session_id: sessionId,
      questions: [
        {
          id: 'q1',
          prompt: 'Choose target database',
          options: [
            { label: 'SQLite', description: 'Embedded local storage' },
            { label: 'Postgres' },
          ],
        },
        {
          id: 'q2',
          prompt: 'Pick extensions',
          multi_select: true,
          options: [{ label: 'WAL' }, { label: 'FTS5' }],
        },
      ],
      draft_answers: {},
      current_index: 0,
      awaiting_free_text: false,
      state: 'pending',
      created_at: '2026-12-20T08:00:00Z',
      expires_at: '2026-12-20T08:15:00Z',
    };
    const clar2: ClarificationItem = {
      kind: 'durable',
      token_id: 'clar_2',
      clarification_id: 'cid_2',
      session_id: sessionId,
      questions: [
        {
          id: 'q_free',
          prompt: 'Describe custom deploy target',
          options: [],
        },
      ],
      draft_answers: {},
      current_index: 0,
      awaiting_free_text: true,
      state: 'pending',
      created_at: '2026-12-20T08:00:00Z',
      expires_at: '2026-12-20T08:15:00Z',
    };

    const bridge = new MockRuntimeBridge(
      createBaseWorkspaceRoutes((path, method, body) => {
        if (path.startsWith('/v1/app/sessions') && method === 'GET' && !path.includes('/events')) {
          return {
            sessions: [
              {
                id: sessionId,
                agent_id: 'main',
                origin: 'app',
                title: 'Clarification Test',
                created_at: '2026-12-20T08:00:00Z',
                updated_at: '2026-12-20T08:00:00Z',
                delivery_mode: 'queue',
              },
            ],
            has_more: false,
          };
        }
        if (path.includes('/events')) {
          return { session_id: sessionId, events: [], has_more_before: false, oldest_seq: 0, latest_seq: 0 };
        }
        if (path === '/v1/app/clarifications') {
          return { clarifications: [clar1, clar2] };
        }
        if (path === '/v1/app/clarifications/clar_1/answer' && method === 'POST') {
          const payload = body as { op?: string; question_index?: number; option_index?: number };
          if (payload.op === 'select') {
            return {
              clarification: { ...clar1, current_index: 1, draft_answers: { q1: { selected: ['SQLite'] } } },
              terminal: false,
            };
          }
          if (payload.op === 'toggle') {
            return {
              clarification: {
                ...clar1,
                current_index: 1,
                draft_answers: { q1: { selected: ['SQLite'] }, q2: { selected: ['WAL'] } },
              },
              terminal: false,
            };
          }
          return {
            clarification: { ...clar1, state: 'answered' },
            terminal: true,
          };
        }
        if (path === '/v1/app/clarifications/clar_2/answer' && method === 'POST') {
          return {
            clarification: { ...clar2, state: 'free_text' },
            terminal: true,
          };
        }
        return undefined;
      }),
    );

    render(<App initialClient={new AuraWorkspaceClient(bridge)} />);

    await waitFor(() => expect(screen.getByText('Choose target database')).toBeInTheDocument());
    expect(screen.getByText('Describe custom deploy target')).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'SQLite' }));
    await waitFor(() => expect(screen.getByText('Pick extensions')).toBeInTheDocument());
    expect(screen.getByTestId('clarification-card-clar_1')).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'WAL' }));
    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Done' })).not.toBeDisabled(),
    );

    fireEvent.click(screen.getByRole('button', { name: 'Done' }));
    await waitFor(() =>
      expect(screen.queryByTestId('clarification-card-clar_1')).not.toBeInTheDocument(),
    );

    const clar1Calls = bridge.calls.filter((c) => c.path === '/v1/app/clarifications/clar_1/answer');
    expect(clar1Calls.map((c) => c.body)).toEqual([
      { op: 'select', question_index: 0, option_index: 0 },
      { op: 'toggle', question_index: 1, option_index: 0 },
      { op: 'done', question_index: 1 },
    ]);

    const freeTextInput = screen.getByLabelText('Clarification response');
    fireEvent.change(freeTextInput, { target: { value: 'eu-west-1 cluster' } });
    fireEvent.click(screen.getByRole('button', { name: 'Send Answer' }));
    await waitFor(() =>
      expect(screen.queryByTestId('clarification-card-clar_2')).not.toBeInTheDocument(),
    );

    const clar2Call = bridge.calls.find((c) => c.path === '/v1/app/clarifications/clar_2/answer');
    expect(clar2Call?.body).toEqual({
      status: 'free_text',
      free_text: 'eu-west-1 cluster',
    });
  });

  it('hydrates full approval and clarification records on minimal live WS frames', async () => {
    window.history.replaceState({}, '', '/');
    const sessionId = 'main/app/hydrate-session';
    let clarIndex = 0;

    const bridge = new MockRuntimeBridge(
      createBaseWorkspaceRoutes((path, method) => {
        if (path.startsWith('/v1/app/sessions') && method === 'GET' && !path.includes('/events')) {
          return {
            sessions: [
              {
                id: sessionId,
                agent_id: 'main',
                origin: 'app',
                title: 'Hydration Session',
                created_at: '2026-12-20T08:00:00Z',
                updated_at: '2026-12-20T08:00:00Z',
                delivery_mode: 'queue',
              },
            ],
            has_more: false,
          };
        }
        if (path.includes('/events')) {
          return { session_id: sessionId, events: [], has_more_before: false, oldest_seq: 0, latest_seq: 0 };
        }
        if (path === '/v1/app/approvals/tok_live_1' && method === 'GET') {
          return {
            token_id: 'tok_live_1',
            approval_id: 'apr_live_1',
            kind: 'tool',
            risk_class: 'high',
            fresh_approval: true,
            unlock_required: false,
            session_id: sessionId,
            turn_id: 'turn_1',
            tool_name: 'shell_exec',
            tool_version: '1',
            arguments_digest: 'b'.repeat(64),
            preview_digest: 'c'.repeat(64),
            card_text: 'Run database migration?',
            standing_allowed: false,
            state: 'pending',
            created_at: '2026-12-20T08:05:00Z',
            expires_at: '2026-12-20T08:15:00Z',
          };
        }
        if (path === '/v1/app/clarifications/clar_live_1' && method === 'GET') {
          return {
            kind: 'durable',
            token_id: 'clar_live_1',
            clarification_id: 'cid_live_1',
            session_id: sessionId,
            questions: [
              { id: 'q1', prompt: 'Hydrated question one', options: [{ label: 'Yes' }] },
              { id: 'q2', prompt: 'Hydrated question two', options: [{ label: 'Confirm' }] },
            ],
            draft_answers: {},
            current_index: clarIndex,
            awaiting_free_text: clarIndex === 1,
            state: 'pending',
            created_at: '2026-12-20T08:05:00Z',
            expires_at: '2026-12-20T08:15:00Z',
          };
        }
        return undefined;
      }),
    );

    render(<App initialClient={new AuraWorkspaceClient(bridge)} />);
    await waitFor(() => expect(screen.getByTestId('chat-workspace')).toBeInTheDocument());
    await waitFor(() => expect(bridge.listeners).not.toBeNull());

    act(() => {
      bridge.emitFrame({
        ws_seq: 30,
        hub_epoch: 'ep-1',
        stream: 'approval',
        type: 'approval.opened',
        session_id: sessionId,
        payload: {
          token_id: 'tok_live_1',
          approval_id: 'apr_live_1',
          kind: 'tool',
          tool_name: 'shell_exec',
          arguments_digest: 'b'.repeat(64),
          unlock_required: false,
          expires_at: '2026-12-20T08:15:00Z',
        },
      });
    });

    await waitFor(() => expect(screen.getByText('Run database migration?')).toBeInTheDocument());
    expect(bridge.notify).toHaveBeenCalledWith(
      'Aura Approval Required',
      'shell_exec: Run database migration?',
    );

    act(() => {
      bridge.emitFrame({
        ws_seq: 31,
        hub_epoch: 'ep-1',
        stream: 'approval',
        type: 'clarification.opened',
        session_id: sessionId,
        payload: {
          token_id: 'clar_live_1',
          clarification_id: 'cid_live_1',
          current_index: 0,
          expires_at: '2026-12-20T08:15:00Z',
        },
      });
    });

    await waitFor(() => expect(screen.getByText('Hydrated question one')).toBeInTheDocument());

    clarIndex = 1;
    act(() => {
      bridge.emitFrame({
        ws_seq: 32,
        hub_epoch: 'ep-1',
        stream: 'approval',
        type: 'clarification.updated',
        session_id: sessionId,
        payload: {
          token_id: 'clar_live_1',
          current_index: 1,
          awaiting_free_text: true,
        },
      });
    });

    await waitFor(() => expect(screen.getByText('Hydrated question two')).toBeInTheDocument());
  });

  it('deduplicates sync slash command output, clears spinner on async commands, and routes confirmation_required into trusted modal', async () => {
    window.history.replaceState({}, '', '/');
    const sessionId = 'main/app/cmd-session';

    const bridge = new MockRuntimeBridge(
      createBaseWorkspaceRoutes((path, method, body) => {
        if (path.startsWith('/v1/app/sessions') && method === 'GET' && !path.includes('/events')) {
          return {
            sessions: [
              {
                id: sessionId,
                agent_id: 'main',
                origin: 'app',
                title: 'Commands Session',
                created_at: '2026-12-20T08:00:00Z',
                updated_at: '2026-12-20T08:00:00Z',
                delivery_mode: 'queue',
              },
            ],
            has_more: false,
          };
        }
        if (path.includes('/events')) {
          return { session_id: sessionId, events: [], has_more_before: false, oldest_seq: 0, latest_seq: 0 };
        }
        if (path.endsWith('/messages') && method === 'POST') {
          const text = String((body as { text?: string })?.text || '');
          if (text === '/status') {
            return {
              kind: 'command',
              command_id: 'cmd_sync_1',
              session_id: sessionId,
              command: 'status',
              lines: ['Runtime healthy'],
            };
          }
          if (text === '/reindex') {
            return {
              kind: 'command_async',
              command_id: 'cmd_async_1',
              session_id: sessionId,
              command: 'reindex',
              lines: [],
            };
          }
          if (text === '/backup create') {
            return {
              kind: 'command',
              command_id: 'cmd_conf_1',
              session_id: sessionId,
              command: 'backup',
              operation_id: 'backup.create',
              confirmation_required: true,
              unlock_required: true,
              request_digest: 'd'.repeat(64),
              preview_digest: 'e'.repeat(64),
              operation_input: { target: 'local' },
              lines: ['Create encrypted snapshot'],
            };
          }
        }
        if (path === '/v1/app/operations/backup.create/challenge' && method === 'POST') {
          return {
            operation_id: 'backup.create',
            device_id: 'dev_web_1',
            nonce: 'f'.repeat(32),
            request_digest: 'd'.repeat(64),
            preview_digest: 'e'.repeat(64),
            expires_at: '2026-12-20T08:15:00Z',
          };
        }
        if (path === '/v1/app/operations/backup.create' && method === 'POST') {
          return {
            kind: 'operation',
            operation_id: 'backup.create',
            lines: ['Backup snapshot saved'],
            untrusted_output: false,
            request_digest: 'd'.repeat(64),
            performed: true,
          };
        }
        return undefined;
      }),
    );

    render(<App initialClient={new AuraWorkspaceClient(bridge)} />);
    await waitFor(() => expect(screen.getByTestId('chat-workspace')).toBeInTheDocument());
    await waitFor(() => expect(bridge.listeners).not.toBeNull());

    const input = screen.getByLabelText('Message Aura');
    fireEvent.change(input, { target: { value: '/status' } });
    fireEvent.click(screen.getByLabelText('Send message'));
    await waitFor(() => expect(screen.getByText('Runtime healthy')).toBeInTheDocument());

    act(() => {
      bridge.emitFrame({
        ws_seq: 40,
        hub_epoch: 'ep-1',
        stream: 'chat',
        type: 'command.result',
        session_id: sessionId,
        payload: {
          kind: 'command',
          command_id: 'cmd_sync_1',
          session_id: sessionId,
          command: 'status',
          lines: ['Runtime healthy'],
        },
      });
    });
    expect(screen.getAllByText('Runtime healthy')).toHaveLength(1);

    fireEvent.change(input, { target: { value: '/reindex' } });
    fireEvent.click(screen.getByLabelText('Send message'));
    await waitFor(() => expect(screen.getByText('Running /reindex...')).toBeInTheDocument());
    expect(screen.queryByTestId('active-turn-controls')).not.toBeInTheDocument();

    act(() => {
      bridge.emitFrame({
        ws_seq: 41,
        hub_epoch: 'ep-1',
        stream: 'chat',
        type: 'command.result',
        session_id: sessionId,
        payload: {
          kind: 'command',
          command_id: 'cmd_async_1',
          session_id: sessionId,
          command: 'reindex',
          lines: ['Reindex finished'],
        },
      });
    });
    expect(screen.queryByText('Running /reindex...')).not.toBeInTheDocument();
    expect(screen.getByText('Reindex finished')).toBeInTheDocument();

    fireEvent.change(input, { target: { value: '/backup create' } });
    fireEvent.click(screen.getByLabelText('Send message'));
    await waitFor(() => expect(screen.getByTestId('trusted-passkey-modal')).toBeInTheDocument());
    expect(screen.getByText('Confirm Operation: backup.create')).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: /Unlock & Execute/i }));
    await waitFor(() => expect(screen.queryByTestId('trusted-passkey-modal')).not.toBeInTheDocument());
    expect(screen.getByText('Backup snapshot saved')).toBeInTheDocument();

    const execCall = bridge.calls.find(
      (c) => c.path === '/v1/app/operations/backup.create' && c.method === 'POST',
    );
    expect(execCall?.body).toMatchObject({
      input: { target: 'local' },
      session_id: sessionId,
      preview_digest: 'e'.repeat(64),
      unlock_proof: expect.objectContaining({ signature_b64: 'c2lnbmF0dXJl' }),
    });
  });

  it('prevents cross-run board bleed, removes answered staff clarifications, and avoids refetching runs on card click', async () => {
    const bridge = new MockRuntimeBridge((path) => {
      if (path.startsWith('/v1/app/activity/runs') && !path.includes('/trace')) {
        return {
          generated_at: '2026-12-20T08:00:00Z',
          runs: [
            {
              kind: 'center',
              id: 'run_1',
              title: 'Run One',
              state: 'running',
              background: true,
              tokens_used: 100,
              cost_micros: 100,
              tainted: false,
              created_at: '2026-12-20T08:00:00Z',
              updated_at: '2026-12-20T08:01:00Z',
            },
            {
              kind: 'center',
              id: 'run_2',
              title: 'Run Two',
              state: 'running',
              background: true,
              tokens_used: 200,
              cost_micros: 200,
              tainted: false,
              created_at: '2026-12-20T08:00:00Z',
              updated_at: '2026-12-20T08:01:00Z',
            },
          ],
          pending_staff_clarifications: [
            {
              token_id: 'staff_tok_1',
              child_id: 'child_1',
              specialist_id: 'coder',
              specialist_name: 'DB Specialist',
              question: 'Keep index?',
              state: 'pending',
              created_at: '2026-12-20T08:01:00Z',
              expires_at: '2026-12-20T08:11:00Z',
            },
          ],
        };
      }
      if (path.includes('/center/run_1/trace')) {
        return { kind: 'center', id: 'run_1', state: 'running', events: [], board_messages: [] };
      }
      if (path.includes('/center/run_2/trace')) {
        return { kind: 'center', id: 'run_2', state: 'running', events: [], board_messages: [] };
      }
      return {};
    });

    const client = new AuraWorkspaceClient(bridge);
    const { rerender } = render(<CommandCenterScreen client={client} latestActivityFrame={null} />);

    await waitFor(() => expect(screen.getByTestId('activity-run-run_2')).toBeInTheDocument());
    expect(screen.getByTestId('staff-clarification-staff_tok_1')).toBeInTheDocument();

    const listCallsBeforeClick = bridge.calls.filter(
      (c) => c.path.startsWith('/v1/app/activity/runs') && !c.path.includes('/trace'),
    ).length;
    expect(listCallsBeforeClick).toBe(1);

    fireEvent.click(screen.getByTestId('activity-run-run_2'));
    await waitFor(() =>
      expect(bridge.calls.some((c) => c.path.includes('/center/run_2/trace'))).toBe(true),
    );
    fireEvent.click(screen.getByRole('tab', { name: /Board/i }));

    const listCallsAfterClick = bridge.calls.filter(
      (c) => c.path.startsWith('/v1/app/activity/runs') && !c.path.includes('/trace'),
    ).length;
    expect(listCallsAfterClick).toBe(1);

    const crossRunFrame: HubFrame = {
      stream: 'activity',
      type: 'activity.center.message',
      payload: {
        run_id: 'run_1',
        seq: 1,
        sender_role: 'specialist',
        sender_name: 'worker-1',
        body: 'Message belonging strictly to Run One',
        tainted: false,
        created_at: '2026-12-20T08:02:00Z',
      },
    };
    rerender(<CommandCenterScreen client={client} latestActivityFrame={crossRunFrame} />);
    expect(screen.queryByText('Message belonging strictly to Run One')).not.toBeInTheDocument();

    const selectedRunFrame: HubFrame = {
      stream: 'activity',
      type: 'activity.center.message',
      payload: {
        run_id: 'run_2',
        seq: 1,
        sender_role: 'specialist',
        sender_name: 'worker-2',
        body: 'Message for Run Two',
        tainted: false,
        created_at: '2026-12-20T08:02:01Z',
      },
    };
    rerender(<CommandCenterScreen client={client} latestActivityFrame={selectedRunFrame} />);
    await waitFor(() => expect(screen.getByText('Message for Run Two')).toBeInTheDocument());

    const answeredStaffFrame: HubFrame = {
      stream: 'activity',
      type: 'activity.staff.clarification',
      payload: {
        token_id: 'staff_tok_1',
        child_id: 'child_1',
        specialist_id: 'coder',
        specialist_name: 'DB Specialist',
        question: 'Keep index?',
        state: 'answered',
        expires_at: '2026-12-20T08:11:00Z',
      },
    };
    rerender(<CommandCenterScreen client={client} latestActivityFrame={answeredStaffFrame} />);
    await waitFor(() =>
      expect(screen.queryByTestId('staff-clarification-staff_tok_1')).not.toBeInTheDocument(),
    );
  });

  it('stops active audio buffer sources on barge-in and returns TalkDrawer to Standby on talk.error and talk.terminated', async () => {
    const createdSources: Array<{
      buffer: unknown;
      onended: (() => void) | null;
      connect: ReturnType<typeof vi.fn>;
      start: ReturnType<typeof vi.fn>;
      stop: ReturnType<typeof vi.fn>;
      disconnect: ReturnType<typeof vi.fn>;
    }> = [];
    const fakeTrack = { stop: vi.fn() };
    Object.defineProperty(navigator, 'mediaDevices', {
      configurable: true,
      value: {
        getUserMedia: vi.fn(async () => ({ getTracks: () => [fakeTrack] })),
      },
    });
    class FakeAudioContext {
      currentTime = 1.5;
      destination = {};
      createMediaStreamSource() {
        return { connect: vi.fn() };
      }
      createBuffer(_channels: number, length: number, sampleRate: number) {
        const data = new Float32Array(length);
        return {
          duration: length / sampleRate,
          getChannelData: () => data,
        };
      }
      createBufferSource() {
        const node = {
          buffer: null as unknown,
          onended: null as (() => void) | null,
          connect: vi.fn(),
          start: vi.fn(),
          stop: vi.fn(),
          disconnect: vi.fn(),
        };
        createdSources.push(node);
        return node;
      }
      close = vi.fn(async () => undefined);
    }
    vi.stubGlobal('AudioContext', FakeAudioContext);

    const engine = new TalkAudioEngine(vi.fn());
    await engine.startCapture();
    engine.playOutboundPCM16(new Uint8Array([0, 1, 2, 3, 4, 5, 6, 7]));
    engine.playOutboundPCM16(new Uint8Array([8, 9, 10, 11]));
    expect(createdSources).toHaveLength(2);

    engine.clearPlaybackQueue();
    expect(createdSources[0].stop).toHaveBeenCalledTimes(1);
    expect(createdSources[0].disconnect).toHaveBeenCalledTimes(1);
    expect(createdSources[1].stop).toHaveBeenCalledTimes(1);
    expect(createdSources[1].disconnect).toHaveBeenCalledTimes(1);

    engine.playOutboundPCM16(new Uint8Array([1, 2, 3, 4]));
    engine.stop();
    expect(createdSources[2].stop).toHaveBeenCalledTimes(1);
    expect(createdSources[2].disconnect).toHaveBeenCalledTimes(1);

    window.history.replaceState({}, '', '/');
    const sessionId = 'main/app/talk-session';
    const bridge = new MockRuntimeBridge(
      createBaseWorkspaceRoutes((path, method) => {
        if (path.startsWith('/v1/app/sessions') && method === 'GET' && !path.includes('/events')) {
          return {
            sessions: [
              {
                id: sessionId,
                agent_id: 'main',
                origin: 'app',
                title: 'Talk Session',
                created_at: '2026-12-20T08:00:00Z',
                updated_at: '2026-12-20T08:00:00Z',
                delivery_mode: 'queue',
              },
            ],
            has_more: false,
          };
        }
        if (path.includes('/events')) {
          return { session_id: sessionId, events: [], has_more_before: false, oldest_seq: 0, latest_seq: 0 };
        }
        return undefined;
      }),
    );

    render(<App initialClient={new AuraWorkspaceClient(bridge)} />);
    await waitFor(() => expect(screen.getByTestId('chat-workspace')).toBeInTheDocument());
    await waitFor(() => expect(bridge.listeners).not.toBeNull());

    fireEvent.click(screen.getAllByLabelText('Toggle Talk Mode')[0]);
    await waitFor(() => expect(screen.getByTestId('talk-mode-panel')).toBeInTheDocument());

    const talkPanel = screen.getByTestId('talk-mode-panel');
    fireEvent.click(within(talkPanel).getByRole('button', { name: /Start Talk Session/i }));
    act(() => {
      bridge.emitFrame({
        ws_seq: 49,
        hub_epoch: 'ep-1',
        stream: 'audio',
        type: 'talk.started',
        session_id: sessionId,
        payload: {
          talk_id: 'talk_live_1',
          session_id: sessionId,
          mode: 'two_way',
          effective_stt: 'server',
          effective_tts: 'server',
          generation_id: 1,
        },
      });
    });
    await waitFor(() => expect(within(talkPanel).getByText(/· Live/)).toBeInTheDocument());

    act(() => {
      bridge.emitFrame({
        ws_seq: 50,
        hub_epoch: 'ep-1',
        stream: 'audio',
        type: 'talk.error',
        session_id: sessionId,
        payload: { code: 'stt_unavailable', message: 'Speech provider unreachable' },
      });
    });

    await waitFor(() => expect(within(talkPanel).getByText(/· Standby/)).toBeInTheDocument());
    expect(within(talkPanel).getByRole('alert')).toHaveTextContent('Speech provider unreachable');
    expect(bridge.sentFrames.some((f) => f.type === 'talk.end')).toBe(true);
    expect(within(talkPanel).getByRole('button', { name: /Start Talk Session/i })).toBeInTheDocument();

    fireEvent.click(within(talkPanel).getByRole('button', { name: /Start Talk Session/i }));
    act(() => {
      bridge.emitFrame({
        ws_seq: 51,
        hub_epoch: 'ep-1',
        stream: 'audio',
        type: 'talk.started',
        session_id: sessionId,
        payload: {
          talk_id: 'talk_live_2',
          session_id: sessionId,
          mode: 'two_way',
          effective_stt: 'server',
          effective_tts: 'server',
          generation_id: 1,
        },
      });
    });
    await waitFor(() => expect(within(talkPanel).getByText(/· Live/)).toBeInTheDocument());

    act(() => {
      bridge.emitFrame({
        ws_seq: 52,
        hub_epoch: 'ep-1',
        stream: 'audio',
        type: 'talk.terminated',
        session_id: sessionId,
        payload: { reason: 'budget_exceeded' },
      });
    });

    await waitFor(() => expect(within(talkPanel).getByText(/· Standby/)).toBeInTheDocument());
    expect(within(talkPanel).getByRole('alert')).toHaveTextContent('Talk session ended: budget exceeded');
  });

  it('resets WS lastWSSeq when hub_epoch changes and clears Composer attachments and errors on session change', async () => {
    const sockets: Array<{
      url: string;
      readyState: number;
      onopen: (() => void) | null;
      onmessage: ((ev: MessageEvent) => void) | null;
      onclose: ((ev: CloseEvent) => void) | null;
      onerror: (() => void) | null;
      send: ReturnType<typeof vi.fn>;
      close: ReturnType<typeof vi.fn>;
    }> = [];

    class FakeWebSocket {
      static readonly OPEN = 1;
      readyState = 1;
      binaryType = 'blob';
      url: string;
      onopen: (() => void) | null = null;
      onmessage: ((ev: MessageEvent) => void) | null = null;
      onclose: ((ev: CloseEvent) => void) | null = null;
      onerror: (() => void) | null = null;
      send = vi.fn();
      close = vi.fn();

      constructor(url: string) {
        this.url = url;
        sockets.push(this);
      }
    }
    vi.stubGlobal('WebSocket', FakeWebSocket);

    const onFrame = vi.fn();
    const wsClient = new WebSocketRealtimeClient({ onFrame }, (ep, seq) => `ws://test?ep=${ep}&seq=${seq}`);
    expect(sockets).toHaveLength(1);

    sockets[0].onmessage?.({
      data: JSON.stringify({ hub_epoch: 'epoch-1', ws_seq: 500, stream: 'chat', type: 'turn.completed' }),
    } as MessageEvent);
    expect(wsClient.getResumeState()).toEqual({ hubEpoch: 'epoch-1', lastWSSeq: 500 });

    sockets[0].onmessage?.({
      data: JSON.stringify({ hub_epoch: 'epoch-2', ws_seq: 1, stream: 'system', type: 'sync.required' }),
    } as MessageEvent);
    expect(wsClient.getResumeState()).toEqual({ hubEpoch: 'epoch-2', lastWSSeq: 1 });

    sockets[0].onmessage?.({
      data: JSON.stringify({ hub_epoch: 'epoch-3', stream: 'system', type: 'sync.required' }),
    } as MessageEvent);
    expect(wsClient.getResumeState()).toEqual({ hubEpoch: 'epoch-3', lastWSSeq: 0 });
    wsClient.close();

    const onUploadAttachment = vi
      .fn()
      .mockResolvedValueOnce({
        primary_artifact_id: 'art_sess_a',
        filename: 'report.pdf',
      })
      .mockRejectedValueOnce(new Error('Upload rejected'));

    const baseProps = {
      turnActive: false,
      deliveryMode: 'queue' as const,
      catalog: { commands: [], groups: [] },
      projects: [],
      activeProject: null,
      nodeTargets: [],
      onChangeProject: vi.fn(),
      onOpenNewProject: vi.fn(),
      onCheckNode: vi.fn(),
      onChangeDeliveryMode: vi.fn(async () => undefined),
      onUploadAttachment,
      onSubmit: vi.fn(async () => undefined),
      onCancelTurn: vi.fn(async () => undefined),
      onOpenRewind: vi.fn(),
      onToggleTalk: vi.fn(),
    };

    const { rerender } = render(<Composer {...baseProps} sessionId="main/app/session-a" />);

    const fileInput = document.querySelector('input[type="file"]') as HTMLInputElement;
    fireEvent.change(fileInput, {
      target: { files: [new File(['hello'], 'report.pdf', { type: 'application/pdf' })] },
    });
    await waitFor(() => expect(screen.getByText('report.pdf')).toBeInTheDocument());

    fireEvent.change(fileInput, {
      target: { files: [new File(['bad'], 'bad.bin', { type: 'application/octet-stream' })] },
    });
    await waitFor(() => expect(screen.getByRole('alert')).toHaveTextContent('Upload rejected'));

    rerender(<Composer {...baseProps} sessionId="main/app/session-b" />);
    expect(screen.queryByText('report.pdf')).not.toBeInTheDocument();
    expect(screen.queryByRole('alert')).not.toBeInTheDocument();
  });

  it('reconciles stuck active turns, prunes streaming placeholders, and refreshes session list on sync.required after offline completion', async () => {
    window.history.replaceState({}, '', '/');
    const sessionId = 'main/app/resync-session';
    let sessionTitle = 'Before Resync';
    let sessionEvents: Array<Record<string, unknown>> = [
      {
        ID: 'ev_1',
        SessionID: sessionId,
        Sequence: 1,
        Kind: 'turn.message',
        Author: 'user',
        Payload: { content: { role: 'user', parts: [{ text: 'Initial prompt' }] } },
        CreatedAt: '2026-12-21T08:00:00Z',
      },
    ];

    const bridge = new MockRuntimeBridge(
      createBaseWorkspaceRoutes((path, method) => {
        if (path.startsWith('/v1/app/sessions') && method === 'GET' && !path.includes('/events')) {
          return {
            sessions: [
              {
                id: sessionId,
                agent_id: 'main',
                origin: 'app',
                title: sessionTitle,
                created_at: '2026-12-21T08:00:00Z',
                updated_at: '2026-12-21T08:01:00Z',
                delivery_mode: 'queue',
              },
            ],
            has_more: false,
          };
        }
        if (path.includes('/events')) {
          const afterSeqMatch = /after_seq=(\d+)/.exec(path);
          const afterSeq = afterSeqMatch ? Number(afterSeqMatch[1]) : 0;
          const filtered = afterSeq > 0
            ? sessionEvents.filter((ev) => Number(ev.Sequence || 0) > afterSeq)
            : sessionEvents;
          return {
            session_id: sessionId,
            events: filtered,
            has_more_before: false,
            oldest_seq: Number(sessionEvents[0]?.Sequence || 0),
            latest_seq: Number(sessionEvents[sessionEvents.length - 1]?.Sequence || 0),
          };
        }
        if (path.endsWith('/messages') && method === 'POST') {
          return { kind: 'turn', turn_id: 'turn_resync_1', session_id: sessionId, state: 'accepted' };
        }
        return undefined;
      }),
    );

    render(<App initialClient={new AuraWorkspaceClient(bridge)} />);
    await waitFor(() => expect(screen.getByText('Initial prompt')).toBeInTheDocument());
    await waitFor(() => expect(bridge.listeners).not.toBeNull());

    const input = screen.getByLabelText('Message Aura');
    fireEvent.change(input, { target: { value: 'Run long task' } });
    fireEvent.click(screen.getByLabelText('Send message'));
    await waitFor(() => expect(screen.getByTestId('active-turn-controls')).toBeInTheDocument());

    act(() => {
      bridge.emitFrame({
        ws_seq: 5,
        hub_epoch: 'ep-1',
        stream: 'chat',
        type: 'model.delta',
        session_id: sessionId,
        turn_id: 'turn_resync_1',
        payload: { text: 'Partial offline stream chunk' },
      });
    });
    expect(screen.getByText('Partial offline stream chunk')).toBeInTheDocument();
    expect(screen.getByText('Streaming')).toBeInTheDocument();

    sessionTitle = 'Updated Title After Offline Completion';
    sessionEvents = [
      ...sessionEvents,
      {
        ID: 'ev_2',
        SessionID: sessionId,
        Sequence: 2,
        TurnID: 'turn_resync_1',
        Kind: 'turn.message',
        Author: 'user',
        Payload: { content: { role: 'user', parts: [{ text: 'Run long task' }] } },
        CreatedAt: '2026-12-21T08:01:01Z',
      },
      {
        ID: 'ev_3',
        SessionID: sessionId,
        Sequence: 3,
        TurnID: 'turn_resync_1',
        Kind: 'turn.message',
        Author: 'assistant',
        Payload: { content: { role: 'model', parts: [{ text: 'Completed answer after reconnect' }] } },
        CreatedAt: '2026-12-21T08:01:05Z',
      },
      {
        ID: 'ev_4',
        SessionID: sessionId,
        Sequence: 4,
        TurnID: 'turn_resync_1',
        Kind: 'turn.completed',
        Author: 'system',
        Payload: {},
        CreatedAt: '2026-12-21T08:01:06Z',
      },
    ];

    const listSessionsBefore = bridge.calls.filter(
      (c) => c.path.startsWith('/v1/app/sessions') && c.method === 'GET' && !c.path.includes('/events'),
    ).length;

    act(() => {
      bridge.emitFrame({
        ws_seq: 1,
        hub_epoch: 'ep-2',
        stream: 'system',
        type: 'sync.required',
      });
    });

    await waitFor(() =>
      expect(screen.getByText('Completed answer after reconnect')).toBeInTheDocument(),
    );
    await waitFor(() =>
      expect(screen.queryByTestId('active-turn-controls')).not.toBeInTheDocument(),
    );
    expect(screen.queryByText('Streaming')).not.toBeInTheDocument();
    expect(screen.queryByText('Partial offline stream chunk')).not.toBeInTheDocument();
    expect(screen.getAllByText('Run long task')).toHaveLength(1);
    expect(screen.getAllByText('Completed answer after reconnect')).toHaveLength(1);

    await waitFor(() =>
      expect(screen.getAllByText('Updated Title After Offline Completion').length).toBeGreaterThan(0),
    );
    const listSessionsAfter = bridge.calls.filter(
      (c) => c.path.startsWith('/v1/app/sessions') && c.method === 'GET' && !c.path.includes('/events'),
    ).length;
    expect(listSessionsAfter).toBeGreaterThan(listSessionsBefore);
  });

  it('preserves attachment-only messages, renders uploaded/inline/generated images in web and tauri modes, and shows optimistic attachment bubbles', async () => {
    window.history.replaceState({}, '', '/');
    const sessionId = 'main/app/attachments-session';
    const historyEvents: Array<Record<string, unknown>> = [
      {
        ID: 'ev_1',
        SessionID: sessionId,
        Sequence: 1,
        Kind: 'turn.message',
        Author: 'user',
        Payload: {
          content: {
            role: 'user',
            parts: [
              {
                fileData: {
                  fileUri: 'artifact://art_uploaded_img',
                  mimeType: 'image/png',
                },
                partMetadata: {
                  'aura.vision.image_ref': JSON.stringify({
                    artifact_id: 'art_uploaded_img',
                    filename: 'architecture.png',
                    mime: 'image/png',
                    width: 800,
                    height: 600,
                  }),
                },
              },
            ],
          },
        },
        CreatedAt: '2026-12-21T09:00:00Z',
      },
      {
        ID: 'ev_2',
        SessionID: sessionId,
        Sequence: 2,
        Kind: 'turn.message',
        Author: 'user',
        Payload: {
          content: {
            role: 'user',
            parts: [
              {
                text: '[attached file: design.pdf (application/pdf, 2048 bytes) artifact_id=att_doc_1]\n\n--- extracted_content ---\nINTERNAL_DOC_DUMP\n--- end_extracted_content ---',
              },
            ],
          },
        },
        CreatedAt: '2026-12-21T09:00:05Z',
      },
      {
        ID: 'ev_3',
        SessionID: sessionId,
        Sequence: 3,
        Kind: 'turn.message',
        Author: 'assistant',
        Payload: {
          content: {
            role: 'model',
            parts: [
              {
                inlineData: {
                  mimeType: 'image/png',
                  data: 'iVBORw0KGgo=',
                },
              },
            ],
          },
        },
        CreatedAt: '2026-12-21T09:00:10Z',
      },
      {
        ID: 'ev_4',
        SessionID: sessionId,
        Sequence: 4,
        Kind: 'file.shared',
        Author: 'Aura',
        Payload: {
          artifact_id: 'att_shared_csv',
          filename: 'metrics.csv',
          media_type: 'text/csv',
          size_bytes: 512,
          caption: 'Exported metrics report',
        },
        CreatedAt: '2026-12-21T09:00:15Z',
      },
    ];

    const bridge = new MockRuntimeBridge(
      createBaseWorkspaceRoutes((path, method) => {
        if (path.startsWith('/v1/app/sessions') && method === 'GET' && !path.includes('/events')) {
          return {
            sessions: [
              {
                id: sessionId,
                agent_id: 'main',
                origin: 'app',
                title: 'Attachments Session',
                created_at: '2026-12-21T09:00:00Z',
                updated_at: '2026-12-21T09:01:00Z',
                delivery_mode: 'queue',
              },
            ],
            has_more: false,
          };
        }
        if (path.includes('/events')) {
          return {
            session_id: sessionId,
            events: historyEvents,
            has_more_before: false,
            oldest_seq: 1,
            latest_seq: 4,
          };
        }
        if (path === '/v1/app/attachments' && method === 'POST') {
          return {
            primary_artifact_id: 'art_opt_img',
            sha256: 'a'.repeat(64),
            kind: 'image',
            filename: 'whiteboard.png',
            media_type: 'image/png',
            size_bytes: 128,
          };
        }
        if (path.endsWith('/messages') && method === 'POST') {
          return { kind: 'turn', turn_id: 'turn_att_1', session_id: sessionId, state: 'accepted' };
        }
        return undefined;
      }),
    );

    const { unmount } = render(<App initialClient={new AuraWorkspaceClient(bridge)} />);

    await waitFor(() =>
      expect(screen.getByTestId('chat-attachment-image-art_uploaded_img')).toBeInTheDocument(),
    );
    const uploadedImg = within(screen.getByTestId('chat-attachment-image-art_uploaded_img')).getByRole('img');
    expect(uploadedImg).toHaveAttribute('src', '/v1/app/attachments/art_uploaded_img');
    expect(uploadedImg).toHaveAttribute('alt', 'architecture.png');

    expect(screen.getByTestId('chat-attachment-chip-att_doc_1')).toHaveTextContent('design.pdf');
    expect(screen.queryByText('INTERNAL_DOC_DUMP')).not.toBeInTheDocument();

    const inlineFigure = screen.getByTestId('chat-attachment-image-ev-3-inline-0');
    expect(within(inlineFigure).getByRole('img')).toHaveAttribute('src', 'data:image/png;base64,iVBORw0KGgo=');

    expect(screen.getByText('Exported metrics report')).toBeInTheDocument();
    expect(screen.getByTestId('chat-attachment-chip-att_shared_csv')).toHaveTextContent('metrics.csv');

    const fileInput = document.querySelector('input[type="file"]') as HTMLInputElement;
    const pngBytes = new Uint8Array([0x89, 0x50, 0x4e, 0x47]);
    const file = new File([pngBytes], 'whiteboard.png', { type: 'image/png' });
    Object.defineProperty(file, 'arrayBuffer', {
      value: async () => pngBytes.buffer.slice(0),
    });
    fireEvent.change(fileInput, { target: { files: [file] } });
    await waitFor(() => expect(screen.getByText('whiteboard.png')).toBeInTheDocument());

    fireEvent.click(screen.getByLabelText('Send message'));
    await waitFor(() =>
      expect(screen.getByTestId('chat-attachment-image-art_opt_img')).toBeInTheDocument(),
    );

    await bridge.subscribed;
    act(() => {
      bridge.emitFrame({
        ws_seq: 50,
        hub_epoch: 'ep-1',
        stream: 'chat',
        type: 'image.generated',
        session_id: sessionId,
        turn_id: 'turn_att_1',
        payload: {
          session_id: sessionId,
          turn_id: 'turn_att_1',
          image: {
            id: 'img_gen_1',
            artifact_id: 'art_gen_1',
            mime: 'image/png',
            width: 1024,
            height: 1024,
            operation: 'generate',
          },
        },
      });
    });

    await waitFor(() =>
      expect(screen.getByTestId('chat-attachment-image-art_gen_1')).toBeInTheDocument(),
    );
    const genFigure = screen.getByTestId('chat-attachment-image-art_gen_1');
    expect(within(genFigure).getByRole('img')).toHaveAttribute('src', '/v1/app/attachments/art_gen_1');
    expect(genFigure).toHaveTextContent('1024×1024');
    expect(genFigure).toHaveTextContent('generate');

    unmount();

    const tauriPng = new Uint8Array([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]);
    const origCreateObjectUrl = URL.createObjectURL;
    const origRevokeObjectUrl = URL.revokeObjectURL;
    const createObjectUrlSpy = vi.fn(() => 'blob:tauri-preview-1');
    const revokeObjectUrlSpy = vi.fn();
    Object.defineProperty(URL, 'createObjectURL', { configurable: true, writable: true, value: createObjectUrlSpy });
    Object.defineProperty(URL, 'revokeObjectURL', { configurable: true, writable: true, value: revokeObjectUrlSpy });

    try {
      const tauriBridge = new MockRuntimeBridge(
        createBaseWorkspaceRoutes((path, method) => {
          if (path.startsWith('/v1/app/sessions') && method === 'GET' && !path.includes('/events')) {
            return {
              sessions: [
                {
                  id: sessionId,
                  agent_id: 'main',
                  origin: 'app',
                  title: 'Tauri Attachments Session',
                  created_at: '2026-12-21T09:00:00Z',
                  updated_at: '2026-12-21T09:01:00Z',
                  delivery_mode: 'queue',
                },
              ],
              has_more: false,
            };
          }
          if (path.includes('/events')) {
            return {
              session_id: sessionId,
              events: [
                {
                  ID: 'ev_t1',
                  SessionID: sessionId,
                  Sequence: 1,
                  Kind: 'turn.message',
                  Author: 'user',
                  Payload: {
                    content: {
                      role: 'user',
                      parts: [
                        {
                          fileData: {
                            fileUri: 'artifact://art_tauri_1',
                            mimeType: 'image/png',
                          },
                        },
                      ],
                    },
                  },
                  CreatedAt: '2026-12-21T09:05:00Z',
                },
              ],
              has_more_before: false,
              oldest_seq: 1,
              latest_seq: 1,
            };
          }
          if (path === '/v1/app/attachments/art_tauri_1' && method === 'GET') {
            return { bytes: tauriPng, contentType: 'image/png' };
          }
          return undefined;
        }),
        { mode: 'tauri' },
      );

      const tauriView = render(<App initialClient={new AuraWorkspaceClient(tauriBridge)} />);
      await waitFor(() =>
        expect(screen.getByTestId('chat-attachment-image-art_tauri_1')).toBeInTheDocument(),
      );
      expect(within(screen.getByTestId('chat-attachment-image-art_tauri_1')).getByRole('img')).toHaveAttribute(
        'src',
        'blob:tauri-preview-1',
      );
      expect(tauriBridge.calls.some((c) => c.path === '/v1/app/attachments/art_tauri_1' && c.method === 'GET')).toBe(
        true,
      );
      expect(createObjectUrlSpy).toHaveBeenCalledTimes(1);

      tauriView.unmount();
      expect(revokeObjectUrlSpy).toHaveBeenCalledWith('blob:tauri-preview-1');
    } finally {
      Object.defineProperty(URL, 'createObjectURL', {
        configurable: true,
        writable: true,
        value: origCreateObjectUrl,
      });
      Object.defineProperty(URL, 'revokeObjectURL', {
        configurable: true,
        writable: true,
        value: origRevokeObjectUrl,
      });
    }
  });

  it('renders image/svg+xml attachments as safe download chips instead of img or SVG blob previews', async () => {
    window.history.replaceState({}, '', '/');
    const sessionId = 'main/app/svg-safety-session';
    const svgPayload = new TextEncoder().encode('<svg xmlns="http://www.w3.org/2000/svg"><script>alert(1)</script></svg>');
    const origCreateObjectUrl = URL.createObjectURL;
    const origRevokeObjectUrl = URL.revokeObjectURL;
    const createdBlobs: Blob[] = [];
    const createObjectUrlSpy = vi.fn((blob: Blob) => {
      createdBlobs.push(blob);
      return `blob:safe-download-${createdBlobs.length}`;
    });
    const revokeObjectUrlSpy = vi.fn();
    Object.defineProperty(URL, 'createObjectURL', { configurable: true, writable: true, value: createObjectUrlSpy });
    Object.defineProperty(URL, 'revokeObjectURL', { configurable: true, writable: true, value: revokeObjectUrlSpy });

    try {
      const bridge = new MockRuntimeBridge(
        createBaseWorkspaceRoutes((path, method) => {
          if (path.startsWith('/v1/app/sessions') && method === 'GET' && !path.includes('/events')) {
            return {
              sessions: [
                {
                  id: sessionId,
                  agent_id: 'main',
                  origin: 'app',
                  title: 'SVG Safety Session',
                  created_at: '2026-12-21T10:00:00Z',
                  updated_at: '2026-12-21T10:01:00Z',
                  delivery_mode: 'queue',
                },
              ],
              has_more: false,
            };
          }
          if (path.includes('/events')) {
            return {
              session_id: sessionId,
              events: [
                {
                  ID: 'ev_svg_1',
                  SessionID: sessionId,
                  Sequence: 1,
                  Kind: 'turn.message',
                  Author: 'user',
                  Payload: {
                    content: {
                      role: 'user',
                      parts: [
                        {
                          fileData: {
                            fileUri: 'artifact://art_svg_file',
                            mimeType: 'image/svg+xml; charset=utf-8',
                          },
                        },
                      ],
                    },
                  },
                  CreatedAt: '2026-12-21T10:00:01Z',
                },
                {
                  ID: 'ev_svg_2',
                  SessionID: sessionId,
                  Sequence: 2,
                  Kind: 'turn.message',
                  Author: 'assistant',
                  Payload: {
                    content: {
                      role: 'model',
                      parts: [
                        {
                          inlineData: {
                            mimeType: 'image/svg+xml',
                            data: 'PHN2Zz48L3N2Zz4=',
                          },
                        },
                      ],
                    },
                  },
                  CreatedAt: '2026-12-21T10:00:02Z',
                },
                {
                  ID: 'ev_svg_3',
                  SessionID: sessionId,
                  Sequence: 3,
                  Kind: 'file.shared',
                  Author: 'Aura',
                  Payload: {
                    artifact_id: 'art_svg_shared',
                    filename: 'vector.svg',
                    media_type: 'image/svg+xml',
                    size_bytes: 96,
                    caption: 'Shared vector asset',
                  },
                  CreatedAt: '2026-12-21T10:00:03Z',
                },
                {
                  ID: 'ev_svg_spoof',
                  SessionID: sessionId,
                  Sequence: 4,
                  Kind: 'turn.message',
                  Author: 'assistant',
                  Payload: {
                    content: {
                      role: 'model',
                      parts: [
                        {
                          fileData: {
                            fileUri: 'artifact://art_spoofed_png',
                            mimeType: 'image/png',
                          },
                        },
                      ],
                    },
                  },
                  CreatedAt: '2026-12-21T10:00:04Z',
                },
              ],
              has_more_before: false,
              oldest_seq: 1,
              latest_seq: 4,
            };
          }
          if (path === '/v1/app/attachments/art_spoofed_png' && method === 'GET') {
            return { bytes: svgPayload, contentType: 'image/svg+xml' };
          }
          if (path === '/v1/app/attachments/art_svg_shared' && method === 'GET') {
            return { bytes: svgPayload, contentType: 'image/svg+xml' };
          }
          return undefined;
        }),
        { mode: 'tauri' },
      );

      render(<App initialClient={new AuraWorkspaceClient(bridge)} />);

      await waitFor(() =>
        expect(screen.getByTestId('chat-attachment-chip-art_svg_file')).toBeInTheDocument(),
      );
      expect(screen.getByTestId('chat-attachment-chip-ev-2-inline-0')).toBeInTheDocument();
      expect(screen.getByTestId('chat-attachment-chip-art_svg_shared')).toBeInTheDocument();
      await waitFor(() =>
        expect(screen.getByTestId('chat-attachment-chip-art_spoofed_png')).toBeInTheDocument(),
      );

      await bridge.subscribed;
      act(() => {
        bridge.emitFrame({
          ws_seq: 90,
          hub_epoch: 'ep-1',
          stream: 'chat',
          type: 'image.generated',
          session_id: sessionId,
          payload: {
            session_id: sessionId,
            image: {
              id: 'img_svg_gen',
              artifact_id: 'art_svg_gen',
              mime: 'image/svg+xml',
            },
          },
        });
      });

      await waitFor(() =>
        expect(screen.getByTestId('chat-attachment-chip-art_svg_gen')).toBeInTheDocument(),
      );
      expect(document.querySelectorAll('img')).toHaveLength(0);
      expect(createdBlobs.some((b) => b.type.includes('svg'))).toBe(false);

      fireEvent.click(screen.getByTestId('chat-attachment-chip-art_svg_shared'));
      await waitFor(() => expect(createObjectUrlSpy).toHaveBeenCalledTimes(1));
      expect(createdBlobs[0]?.type).toBe('application/octet-stream');
      expect(revokeObjectUrlSpy).not.toHaveBeenCalled();
    } finally {
      Object.defineProperty(URL, 'createObjectURL', {
        configurable: true,
        writable: true,
        value: origCreateObjectUrl,
      });
      Object.defineProperty(URL, 'revokeObjectURL', {
        configurable: true,
        writable: true,
        value: origRevokeObjectUrl,
      });
    }
  });
});
