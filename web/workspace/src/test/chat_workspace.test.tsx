import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { describe, expect, it } from 'vitest';
import { App } from '../App';
import { AuraWorkspaceClient } from '../api/client';
import { MockRuntimeBridge } from './mockBridge';

function createChatMockBridge() {
  const sessions = [
    {
      id: 'main/app/aaaaaaaaaaaaaaaaaaaaaaaaaa',
      agent_id: 'main',
      origin: 'app',
      title: 'Backend Refactor',
      created_at: '2026-12-20T08:00:00Z',
      updated_at: '2026-12-20T08:10:00Z',
      delivery_mode: 'queue' as const,
    },
  ];
  let events: Array<Record<string, unknown>> = [
    {
      ID: 'ev_1',
      SessionID: 'main/app/aaaaaaaaaaaaaaaaaaaaaaaaaa',
      Sequence: 1,
      Kind: 'turn.message',
      Author: 'user',
      Payload: { content: { role: 'user', parts: [{ text: 'Inspect diff' }] } },
      CreatedAt: '2026-12-20T08:01:00Z',
    },
    {
      ID: 'ev_2',
      SessionID: 'main/app/aaaaaaaaaaaaaaaaaaaaaaaaaa',
      Sequence: 2,
      Kind: 'turn.message',
      Author: 'assistant',
      Payload: {
        content: {
          role: 'model',
          parts: [
            {
              text: 'Here is a safe link [Safe](https://example.com) and blocked [Bad](javascript:alert(1)) <script>alert(1)</script>\n\n```diff\n-oldLine()\n+newLine()\n```',
            },
          ],
        },
      },
      CreatedAt: '2026-12-20T08:02:00Z',
    },
  ];

  const bridge = new MockRuntimeBridge((path, method, body) => {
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
    if (path.startsWith('/v1/app/sessions') && method === 'GET' && !path.includes('/events')) {
      return { sessions: [...sessions], has_more: false };
    }
    if (path.includes('/events')) {
      return {
        session_id: 'main/app/aaaaaaaaaaaaaaaaaaaaaaaaaa',
        events,
        has_more_before: false,
        oldest_seq: 1,
        latest_seq: Number(events[events.length - 1]?.Sequence || 0),
      };
    }
    if (path === '/v1/app/commands') {
      return {
        commands: [
          { name: 'status', summary: 'Show runtime status', turn_starting: false },
          { name: 'rewind', summary: 'Rewind workspace checkpoint', turn_starting: false },
        ],
        groups: [],
      };
    }
    if (path === '/v1/app/approvals') {
      return {
        approvals: [
          {
            token_id: 'tok_app_1',
            approval_id: 'apr_1',
            kind: 'tool',
            risk_class: 'high',
            fresh_approval: true,
            unlock_required: true,
            session_id: 'main/app/aaaaaaaaaaaaaaaaaaaaaaaaaa',
            turn_id: 'turn_1',
            tool_name: 'shell_exec',
            tool_version: '1',
            arguments_digest: 'a'.repeat(64),
            card_text: 'Run git reset --hard?',
            standing_allowed: false,
            state: 'pending',
            created_at: '2026-12-20T08:05:00Z',
            expires_at: '2026-12-20T08:15:00Z',
          },
        ],
      };
    }
    if (path === '/v1/app/approvals/tok_app_1/challenge' && method === 'POST') {
      return {
        token_id: 'tok_app_1',
        device_id: 'dev_web_1',
        nonce: 'n'.repeat(32),
        arguments_digest: 'a'.repeat(64),
        expires_at: '2026-12-20T08:15:00Z',
      };
    }
    if (path === '/v1/app/approvals/tok_app_1/resolve' && method === 'POST') {
      return { token_id: 'tok_app_1', decision: 'approved' };
    }
    if (path === '/v1/app/clarifications') {
      return { clarifications: [] };
    }
    if (path === '/v1/app/canvas/panels') {
      return { panels: [] };
    }
    if (path.startsWith('/v1/app/workspace/tree')) {
      return { root_label: 'aura', path: '', entries: [], truncated: false };
    }
    if (path.endsWith('/title') && method === 'PATCH') {
      sessions[0].title = String((body as { title?: string }).title || sessions[0].title);
      return { session_id: sessions[0].id, title: sessions[0].title };
    }
    if (path.endsWith('/mode') && method === 'PATCH') {
      sessions[0].delivery_mode = (body as { mode: 'queue' }).mode;
      return { session_id: sessions[0].id, effective_mode: sessions[0].delivery_mode };
    }
    if (path.endsWith('/messages') && method === 'POST') {
      return { kind: 'turn', turn_id: 'turn_99', session_id: sessions[0].id, state: 'accepted' };
    }
    if (path.endsWith('/continue') && method === 'POST') {
      const forkedId = 'main/app/bbbbbbbbbbbbbbbbbbbbbbbbbb';
      sessions.push({ ...sessions[0], id: forkedId, title: 'Backend Refactor (Fork)' });
      return { session_id: forkedId, fork_id: 'fork_1' };
    }
    if (path.startsWith('/v1/app/sessions/') && method === 'DELETE') {
      return { deleted: true };
    }
    if (path === '/v1/app/attachments' && method === 'POST') {
      return { primary_artifact_id: 'art_123', sha256: 'f'.repeat(64), kind: 'document' };
    }
    return {};
  });

  return {
    bridge,
    pushMissedEvent: () => {
      events = [
        ...events,
        {
          ID: 'ev_3',
          SessionID: 'main/app/aaaaaaaaaaaaaaaaaaaaaaaaaa',
          Sequence: 3,
          Kind: 'turn.message',
          Author: 'assistant',
          Payload: { content: { role: 'model', parts: [{ text: 'Resynced missed event after sync.required' }] } },
          CreatedAt: '2026-12-20T08:06:00Z',
        },
      ];
    },
  };
}

describe('Chat Workspace, Zero-Bloat Composer, Slash Autocomplete, Streaming & Approvals', () => {
  it('renders PascalCase turn.Event history, XSS-safe Markdown + diff, zero idle composer bars, Tune overrides, canonical WS model.delta + sync.required, and strict approval unlock', async () => {
    window.history.replaceState({}, '', '/');
    const { bridge, pushMissedEvent } = createChatMockBridge();
    const client = new AuraWorkspaceClient(bridge);

    render(<App initialClient={client} />);

    await waitFor(() => expect(screen.getByTestId('chat-workspace')).toBeInTheDocument());

    expect(screen.queryByTestId('active-turn-controls')).not.toBeInTheDocument();
    expect(screen.queryByTestId('active-override-chips')).not.toBeInTheDocument();
    expect(document.querySelector('script')).toBeNull();
    expect(screen.getByText('+newLine()')).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Tune' }));
    expect(screen.getByTestId('tune-popover')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Deep' }));
    fireEvent.click(screen.getByRole('button', { name: 'High' }));
    fireEvent.change(screen.getByLabelText('Pinned Skill'), { target: { value: 'code-review' } });

    expect(screen.getByTestId('active-override-chips')).toHaveTextContent('Speed: deep');
    expect(screen.getByTestId('active-override-chips')).toHaveTextContent('Effort: high');
    expect(screen.getByTestId('active-override-chips')).toHaveTextContent('skill:code-review');

    const input = screen.getByLabelText('Message Aura');
    fireEvent.change(input, { target: { value: '/sta' } });
    expect(screen.getByTestId('slash-autocomplete')).toHaveTextContent('/status');

    fireEvent.change(input, { target: { value: 'Run tests' } });
    fireEvent.click(screen.getByLabelText('Send message'));

    await waitFor(() => expect(screen.getByTestId('active-turn-controls')).toBeInTheDocument());
    const msgCall = bridge.calls.find((c) => c.path.endsWith('/messages'));
    expect(msgCall?.body).toMatchObject({
      text: 'Run tests',
      tier_hint: 'deep',
      effort_hint: 'high',
      skill: 'code-review',
    });

    act(() => {
      bridge.emitFrame({
        ws_seq: 10,
        hub_epoch: 'ep1',
        stream: 'chat',
        type: 'model.delta',
        session_id: 'main/app/aaaaaaaaaaaaaaaaaaaaaaaaaa',
        turn_id: 'turn_99',
        payload: { text: 'Streaming token chunk', index: 1 },
      });
    });
    expect(screen.getByText('Streaming token chunk')).toBeInTheDocument();

    pushMissedEvent();
    act(() => {
      bridge.emitFrame({
        ws_seq: 11,
        hub_epoch: 'ep2',
        stream: 'system',
        type: 'sync.required',
      });
    });
    await waitFor(() => expect(screen.getByText('Resynced missed event after sync.required')).toBeInTheDocument());

    expect(screen.getByTestId('trusted-approval-overlay')).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: /Unlock & Approve/i }));
    await waitFor(() => expect(screen.queryByTestId('approval-card-tok_app_1')).not.toBeInTheDocument());

    const challengeCall = bridge.calls.find((c) => c.path === '/v1/app/approvals/tok_app_1/challenge');
    expect(challengeCall?.body).toEqual({ action: 'approve' });

    const resolveCall = bridge.calls.find((c) => c.path === '/v1/app/approvals/tok_app_1/resolve');
    const proof = (resolveCall?.body as { unlock_proof?: Record<string, unknown> })?.unlock_proof;
    expect(proof?.signature_b64).toBe('c2lnbmF0dXJl');
    expect('signature' in (proof || {})).toBe(false);
  });
});
