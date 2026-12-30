import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { AuraWorkspaceClient } from '../api/client';
import { App } from '../App';
import { BudgetLimitCard } from '../features/chat/BudgetLimitCard';
import { MockRuntimeBridge } from './mockBridge';

describe('Daily and monthly spending-limit chat cards', () => {
  it('renders daily limit card, doubles usage.daily_budget_micros via hot config apply, and resends kept message once', async () => {
    window.history.replaceState({}, '', '/chat/sess-1');
    const sentMessages: Array<Record<string, unknown>> = [];
    const appliedPatches: Array<Record<string, unknown>> = [];

    const bridge = new MockRuntimeBridge((path, method, body) => {
      if (path === '/v1/app/web/me') {
        return {
          device_id: 'dev_1',
          owner_id: 'owner_1',
          device_name: 'Chrome on Linux',
          platform: 'web',
          capabilities: ['chat', 'approvals', 'config_admin'],
          csrf_token: 'csrf_1',
          passkey_enrolled: true,
        };
      }
      if (path === '/v1/app/setup/progress') {
        return { needs_ai: false, owner_name: 'Angga', time_zone: 'Asia/Jakarta', approval_mode: 'auto_safe', config_file: '', locked: [] };
      }
      if (path === '/v1/app/personas') {
        return { default_agent_id: 'main', personas: [{ id: 'main', name: 'Aura', description: '', model_route: 'default' }] };
      }
      if (path.startsWith('/v1/app/sessions') && method === 'GET' && !path.includes('/events')) {
        return {
          sessions: [{ id: 'sess-1', agent_id: 'main', title: 'Chat', origin: 'app', updated_at: '2026-12-25T10:00:00Z' }],
          has_more: false,
        };
      }
      if (path.includes('/events')) {
        return {
          events: [
            { sequence: 1, kind: 'user.message', author: 'user', payload: { text: 'Summarize my notes' } },
          ],
          latest_sequence: 1,
          has_more: false,
        };
      }
      if (path.includes('/messages') && method === 'POST') {
        sentMessages.push((body || {}) as Record<string, unknown>);
        return { kind: 'turn', turn_id: 'turn_2', session_id: 'sess-1', state: 'accepted' };
      }
      if (path === '/v1/app/config' && method === 'GET') {
        return {
          active_revision: 5,
          global_revision: 5,
          node_local_revision: 0,
          config_mode: 'ui',
          safe_mode: false,
          pending_restart: false,
          pending_restart_fields: [],
          etag: '"5"',
          config: {},
          provenance: {},
        };
      }
      if (path === '/v1/app/config/validate' && method === 'POST') {
        return {
          valid: true,
          tier_required: 1,
          biometric_required: false,
          restart_required: false,
          canonical_patch_sha256: 'a'.repeat(64),
          diff: [],
        };
      }
      if (path === '/v1/app/config/apply' && method === 'POST') {
        appliedPatches.push((body || {}) as Record<string, unknown>);
        return { revision: 6, active_revision: 6, global_revision: 6, node_local_revision: 0, tier_applied: 1, restart_required: false };
      }
      return {};
    });

    render(<App initialClient={new AuraWorkspaceClient(bridge)} />);
    await waitFor(() => expect(screen.getByText('Summarize my notes')).toBeInTheDocument());

    await bridge.subscribed;
    bridge.emitFrame({
      stream: 'chat',
      type: 'turn.failed',
      session_id: 'sess-1',
      session_seq: 2,
      turn_id: 'turn_1',
      payload: {
        code: 'budget_exhausted',
        reason: 'daily',
        limit_micros: 10_000_000,
        resets_at: '2026-12-26T00:00:00+07:00',
        provider: 'openai',
      },
    });

    await waitFor(() => expect(screen.getByTestId('budget-limit-card')).toBeInTheDocument());
    expect(screen.getByText("Today's $10 limit is reached")).toBeInTheDocument();
    expect(
      screen.getByText('Nothing more goes to OpenAI until midnight unless you allow it. Your message is kept.'),
    ).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Raise to $20 a day' }));

    await waitFor(() => expect(appliedPatches).toHaveLength(1));
    expect(appliedPatches[0]).toMatchObject({
      base_revision: 5,
      patch: { usage: { daily_budget_micros: 20_000_000 } },
    });
    await waitFor(() => expect(sentMessages).toHaveLength(1));
    expect(sentMessages[0]).toMatchObject({ text: 'Summarize my notes' });
    await waitFor(() => expect(screen.queryByTestId('budget-limit-card')).not.toBeInTheDocument());
  });

  it('handles monthly, principal, pool, and scope reasons across budget_exhausted and scope_budget_exhausted', async () => {
    const onRaiseLimit = vi.fn(async () => undefined);
    const onOpenBudgetSettings = vi.fn();
    const onDismiss = vi.fn();

    const monthlyView = render(
      <BudgetLimitCard
        failure={{
          code: 'budget_exhausted',
          reason: 'monthly',
          limitMicros: 200_000_000,
          resetsAt: '2027-01-01T00:00:00Z',
          provider: 'anthropic',
          keptMessageText: 'Draft a reply',
        }}
        onRaiseLimit={onRaiseLimit}
        onOpenBudgetSettings={onOpenBudgetSettings}
        onDismiss={onDismiss}
      />,
    );
    expect(screen.getByText(/\$200 limit is reached/i)).toBeInTheDocument();
    expect(screen.getByRole('button', { name: 'Raise to $400 a month' })).toBeInTheDocument();
    fireEvent.click(screen.getByRole('button', { name: 'Raise to $400 a month' }));
    await waitFor(() =>
      expect(onRaiseLimit).toHaveBeenCalledWith({
        period: 'monthly',
        nextLimitMicros: 400_000_000,
        keptMessageText: 'Draft a reply',
      }),
    );
    monthlyView.unmount();

    for (const [code, reason] of [
      ['budget_exhausted', 'principal'],
      ['budget_exhausted', 'pool'],
      ['scope_budget_exhausted', 'scope'],
    ] as const) {
      onOpenBudgetSettings.mockClear();
      onDismiss.mockClear();
      const view = render(
        <BudgetLimitCard
          failure={{
            code,
            reason,
            limitMicros: 5_000_000,
            resetsAt: '2026-12-26T00:00:00Z',
          }}
          onRaiseLimit={onRaiseLimit}
          onOpenBudgetSettings={onOpenBudgetSettings}
          onDismiss={onDismiss}
        />,
      );
      expect(screen.getByText('A spending limit stopped this')).toBeInTheDocument();
      fireEvent.click(screen.getByRole('button', { name: 'Open Budget Settings' }));
      expect(onOpenBudgetSettings).toHaveBeenCalledTimes(1);
      expect(onDismiss).toHaveBeenCalledTimes(1);
      view.unmount();
    }
  });
});
