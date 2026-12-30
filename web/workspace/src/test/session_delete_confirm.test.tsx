import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { beforeEach, describe, expect, it } from 'vitest';
import { App } from '../App';
import { AuraWorkspaceClient } from '../api/client';
import { AuraApiError } from '../platform/bridge';
import { MockRuntimeBridge } from './mockBridge';

const PARENT = 'main/app/aaaaaaaaaaaaaaaaaaaaaaaaaa';
const FORK = 'main/app/bbbbbbbbbbbbbbbbbbbbbbbbbb';

function session(id: string, title: string) {
  return {
    id,
    agent_id: 'main',
    origin: 'app',
    title,
    created_at: '2026-12-20T08:00:00Z',
    updated_at: '2026-12-20T08:10:00Z',
    delivery_mode: 'queue' as const,
  };
}

function createBridge({ hasForks = false, failure }: { hasForks?: boolean; failure?: AuraApiError } = {}) {
  let sessions = [session(PARENT, 'Weekend plan'), session(FORK, 'Weekend plan fork')];
  return new MockRuntimeBridge((path, method) => {
    if (path === '/v1/app/web/me') {
      return {
        device_id: 'dev_web_1',
        owner_id: 'owner_1',
        device_name: 'Browser',
        platform: 'web',
        capabilities: ['chat', 'config_admin'],
        csrf_token: 'csrf_tok',
      };
    }
    if (path === '/v1/app/personas') {
      return { default_agent_id: 'main', personas: [{ id: 'main', name: 'Aura', is_default: true }] };
    }
    if (path.startsWith('/v1/app/sessions/') && method === 'DELETE') {
      if (failure) return failure;
      const cascade = path.endsWith('cascade_forks=true');
      if (hasForks && !cascade) return new AuraApiError(409, 'session_has_forks', 'session has forks');
      const deleted = cascade ? [PARENT, FORK] : [PARENT];
      sessions = sessions.filter((s) => !deleted.includes(s.id));
      return { deleted: true, deleted_session_ids: deleted };
    }
    if (path.includes('/events')) {
      return { session_id: PARENT, events: [], has_more_before: false, oldest_seq: 0, latest_seq: 0 };
    }
    if (path.startsWith('/v1/app/sessions') && method === 'GET') {
      return { sessions: [...sessions], has_more: false };
    }
    if (path === '/v1/app/commands') return { commands: [], groups: [] };
    if (path === '/v1/app/approvals') return { approvals: [] };
    if (path === '/v1/app/clarifications') return { clarifications: [] };
    if (path === '/v1/app/canvas/panels') return { panels: [] };
    return {};
  });
}

function deleteCalls(bridge: MockRuntimeBridge) {
  return bridge.calls.filter((call) => call.method === 'DELETE' && call.path.startsWith('/v1/app/sessions/'));
}

async function openDeletePrompt(bridge: MockRuntimeBridge) {
  render(<App initialClient={new AuraWorkspaceClient(bridge)} />);
  const trash = await screen.findByRole('button', { name: 'Delete Weekend plan' });
  trash.focus();
  fireEvent.click(trash);
  return { trash, dialog: await screen.findByRole('dialog', { name: 'Delete session?' }) };
}

describe('deleting a chat', () => {
  beforeEach(() => {
    window.history.replaceState({}, '', '/');
  });

  it('asks first and keeps the chat when cancelled with Escape', async () => {
    const bridge = createBridge();
    const { trash, dialog } = await openDeletePrompt(bridge);

    expect(dialog).toHaveTextContent('This permanently removes "Weekend plan" and its messages across your devices.');
    expect(within(dialog).getByRole('button', { name: 'Cancel' })).toHaveFocus();
    expect(deleteCalls(bridge)).toHaveLength(0);

    fireEvent.keyDown(document, { key: 'Escape' });

    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Delete session?' })).not.toBeInTheDocument());
    expect(deleteCalls(bridge)).toHaveLength(0);
    expect(trash).toHaveFocus();
  });

  it('removes the chat only after confirmation', async () => {
    const bridge = createBridge();
    const { dialog } = await openDeletePrompt(bridge);

    fireEvent.click(within(dialog).getByRole('button', { name: 'Delete' }));

    await waitFor(() =>
      expect(screen.queryByRole('button', { name: 'Delete Weekend plan' })).not.toBeInTheDocument(),
    );
    expect(screen.getByRole('button', { name: 'Delete Weekend plan fork' })).toBeInTheDocument();
    expect(deleteCalls(bridge).map((call) => call.path.split('?')[1])).toEqual(['cascade_forks=false']);
    await waitFor(() => expect(screen.getByRole('button', { name: 'New Chat' })).toHaveFocus());
  });

  it('asks again before deleting forked chats along with the original', async () => {
    const bridge = createBridge({ hasForks: true });
    const { dialog } = await openDeletePrompt(bridge);

    fireEvent.click(within(dialog).getByRole('button', { name: 'Delete' }));
    const forks = await screen.findByRole('dialog', { name: 'Session has forked chats' });

    await waitFor(() => expect(within(forks).getByRole('button', { name: 'Cancel' })).toHaveFocus());
    fireEvent.click(within(forks).getByRole('button', { name: 'Delete session and forked chats' }));

    await waitFor(() =>
      expect(screen.queryByRole('button', { name: 'Delete Weekend plan fork' })).not.toBeInTheDocument(),
    );
    expect(deleteCalls(bridge).map((call) => call.path.split('?')[1])).toEqual([
      'cascade_forks=false',
      'cascade_forks=true',
    ]);
  });

  it('explains a refused delete in plain words and keeps focus in the dialog', async () => {
    const bridge = createBridge({
      failure: new AuraApiError(409, 'session_busy', 'session_busy: cancel the active turn before deleting this session'),
    });
    const { dialog } = await openDeletePrompt(bridge);

    fireEvent.click(within(dialog).getByRole('button', { name: 'Delete' }));

    expect(await within(dialog).findByRole('alert')).toHaveTextContent(
      'Aura is still replying in this chat. Stop the reply or wait for it to finish, then delete.',
    );
    expect(dialog).not.toHaveTextContent('session_busy');
    await waitFor(() => expect(within(dialog).getByRole('button', { name: 'Cancel' })).toHaveFocus());
    expect(screen.getByRole('button', { name: 'Delete Weekend plan' })).toBeInTheDocument();
  });

  it('closes the prompt when the chat is already gone', async () => {
    const bridge = createBridge({ failure: new AuraApiError(404, 'not_found', 'session not found') });
    const { dialog } = await openDeletePrompt(bridge);

    fireEvent.click(within(dialog).getByRole('button', { name: 'Delete' }));

    await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Delete session?' })).not.toBeInTheDocument());
    expect(screen.queryByRole('button', { name: 'Delete Weekend plan' })).not.toBeInTheDocument();
  });

  it('drops the forks too when another device deletes a chat with them', async () => {
    const bridge = createBridge();
    render(<App initialClient={new AuraWorkspaceClient(bridge)} />);
    await screen.findByRole('button', { name: 'Delete Weekend plan fork' });

    await bridge.subscribed;
    act(() =>
      bridge.emitFrame({
        stream: 'chat',
        type: 'session.deleted',
        session_id: PARENT,
        payload: { session_id: PARENT, deleted_session_ids: [PARENT, FORK] },
      }),
    );

    await waitFor(() =>
      expect(screen.queryByRole('button', { name: 'Delete Weekend plan fork' })).not.toBeInTheDocument(),
    );
  });
});
