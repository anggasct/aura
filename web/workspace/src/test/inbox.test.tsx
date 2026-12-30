import { act, fireEvent, render, screen, waitFor } from '@testing-library/react';
import { describe, expect, it, vi } from 'vitest';
import { App } from '../App';
import { AuraWorkspaceClient } from '../api/client';
import type { InboxItem, InboxListResponse } from '../api/types';
import { ChatWorkspace } from '../features/chat/ChatWorkspace';
import { Composer, type ComposerSubmitPayload } from '../features/chat/Composer';
import { InboxScreen } from '../features/inbox/InboxScreen';
import { AuraApiError } from '../platform/bridge';
import { MockRuntimeBridge } from './mockBridge';

function makePermissionItem(overrides: Partial<InboxItem> = {}): InboxItem {
  return {
    id: 'tok-perm-1',
    token_id: 'tok-perm-1',
    kind: 'permission',
    group: 'waits',
    status: 'open',
    title: 'Allow editing readme file?',
    summary: 'Aura wants to update README.md in your workspace.',
    why: 'Add setup steps requested in chat.',
    can_allow_standing: true,
    rule_label: 'Allow writing files for 7 days',
    session_id: 'sess-1',
    session_title: 'Docs cleanup',
    request_digest: 'a'.repeat(64),
    preview_digest: 'b'.repeat(64),
    created_at: '2026-12-26T10:00:00Z',
    technical: {
      token_id: 'tok-perm-1',
      tool_name: 'files.write',
      digest: 'a'.repeat(64),
      session_id: 'sess-1',
    },
    ...overrides,
  };
}

describe('Inbox Needs you, Done, Rewind, and Shared Chat Card', () => {
  it('renders Needs you items, advances focus on decision, and keeps technical jargon inside Technical details', async () => {
    const resolvedCalls: Array<{ path: string; body: unknown }> = [];
    const bridge = new MockRuntimeBridge((path, _method, body) => {
      if (path.startsWith('/v1/app/inbox')) {
        const res: InboxListResponse = {
          view: 'needs',
          needs: 2,
          updates_unseen: 0,
          unavailable: ['automation'],
          items: [
            makePermissionItem(),
            makePermissionItem({
              id: 'tok-perm-2',
              token_id: 'tok-perm-2',
              title: 'Run tests in project?',
              can_allow_standing: false,
            }),
          ],
        };
        return res;
      }
      if (path === '/v1/app/approvals/tok-perm-1/resolve') {
        resolvedCalls.push({ path, body });
        return { token_id: 'tok-perm-1', decision: 'rejected' };
      }
      return {};
    });

    const client = new AuraWorkspaceClient(bridge);
    const onCountsChanged = vi.fn();

    render(
      <InboxScreen
        client={client}
        activeTab="needs_you"
        onSelectTab={vi.fn()}
        deviceId="dev-1"
        onCountsChanged={onCountsChanged}
      />,
    );

    await waitFor(() => expect(screen.getByText('Allow editing readme file?')).toBeInTheDocument());
    expect(screen.getByTestId('inbox-unavailable')).toHaveTextContent('automation');
    expect(screen.getByText('Allow for 7 days')).toBeInTheDocument();

    // Visible copy outside <details> must not expose raw field jargon
    const card = screen.getByTestId('inbox-card-permission-tok-perm-1');
    const summaryText = card.querySelector('.inbox-card-body')?.textContent || '';
    expect(summaryText).not.toMatch(/tool_name|token_id|clarification|handoff/);

    fireEvent.click(screen.getByRole('button', { name: "Don't allow" }));
    fireEvent.change(screen.getByPlaceholderText('Tell Aura what to do instead'), {
      target: { value: 'Edit CHANGELOG.md instead' },
    });
    fireEvent.click(screen.getByRole('button', { name: "Don't allow" }));

    await waitFor(() => expect(resolvedCalls.length).toBe(1));
    expect(resolvedCalls[0].body).toMatchObject({
      action: 'reject',
      note: 'Edit CHANGELOG.md instead',
    });
    expect(onCountsChanged).toHaveBeenCalledWith(1);
    await waitFor(() => expect(screen.getByText('Run tests in project?')).toBeInTheDocument());
    await waitFor(() => {
      const nextHeading = screen.getByRole('heading', { name: 'Run tests in project?' });
      expect(document.activeElement).toBe(nextHeading);
    });
    const liveStatus = screen
      .getAllByRole('status')
      .find((el) => el.getAttribute('aria-live') === 'polite');
    expect(liveStatus).toHaveTextContent(/1 item needs you|items need you/);
  });

  it('shows empty state, no permission state, and cancelled unlock state', async () => {
    const emptyBridge = new MockRuntimeBridge((path) => {
      if (path.startsWith('/v1/app/inbox')) {
        return { view: 'needs', needs: 0, updates_unseen: 0, items: [] } satisfies InboxListResponse;
      }
      return {};
    });
    const onStartChat = vi.fn();
    const { rerender } = render(
      <InboxScreen
        client={new AuraWorkspaceClient(emptyBridge)}
        activeTab="needs_you"
        onSelectTab={vi.fn()}
        onStartChat={onStartChat}
      />,
    );
    await waitFor(() => expect(screen.getByText('Nothing needs you')).toBeInTheDocument());
    fireEvent.click(screen.getByRole('button', { name: 'Chat with Aura' }));
    expect(onStartChat).toHaveBeenCalledTimes(1);

    const deniedBridge = new MockRuntimeBridge(() => {
      throw new AuraApiError(403, 'capability_denied', 'missing approvals');
    });
    rerender(
      <InboxScreen
        client={new AuraWorkspaceClient(deniedBridge)}
        activeTab="needs_you"
        onSelectTab={vi.fn()}
      />,
    );
    await waitFor(() =>
      expect(screen.getByText("This device isn't allowed to approve requests")).toBeInTheDocument(),
    );
  });

  it('renders unsure item unlock mark, guest pairing code, deleted chat notice, and outside badge', async () => {
    const calls: string[] = [];
    const bridge = new MockRuntimeBridge((path) => {
      calls.push(path);
      if (path.startsWith('/v1/app/inbox')) {
        return {
          view: 'needs',
          needs: 2,
          updates_unseen: 0,
          items: [
            {
              id: 'eff-1',
              kind: 'unsure',
              group: 'problem',
              status: 'open',
              title: 'Could not tell if email send finished',
              summary: 'Aura lost touch before confirming whether it went through.',
              outside_content: true,
              outside_label: 'From a message',
              session_id: 'deleted-sess',
              session_missing: true,
              created_at: '2026-12-26T10:00:00Z',
              unsure: { intent_id: 'eff-1', tool_name: 'email.send', state: 'unknown' },
            },
            {
              id: 'guest-1',
              kind: 'guest_pairing',
              group: 'decide',
              status: 'open',
              title: 'Guest pairing request from alex',
              subtitle: 'discord',
              created_at: '2026-12-26T10:01:00Z',
              device: {
                device_name: 'alex',
                channel: 'discord',
                principal_id: 'guest-1',
                code_required: true,
              },
            },
          ],
        } satisfies InboxListResponse;
      }
      if (path === '/v1/app/inbox/effects/eff-1/challenge') {
        return {
          nonce: 'n'.repeat(32),
          operation_id: 'inbox.effect.mark',
          device_id: 'dev-1',
          request_digest: 'r'.repeat(64),
          preview_digest: 'p'.repeat(64),
          expires_at: '2026-12-26T10:05:00Z',
        };
      }
      if (path === '/v1/app/inbox/effects/eff-1/mark') {
        return { resolved: true, intent_id: 'eff-1', state: 'succeeded', succeeded: true, reason: 'owner checked' };
      }
      return {};
    });

    render(
      <InboxScreen
        client={new AuraWorkspaceClient(bridge)}
        activeTab="needs_you"
        onSelectTab={vi.fn()}
        deviceId="dev-1"
        onOpenSession={vi.fn()}
      />,
    );

    await waitFor(() =>
      expect(screen.getByText('Could not tell if email send finished')).toBeInTheDocument(),
    );
    expect(screen.getByTestId('inbox-outside-badge')).toHaveTextContent('From a message');
    expect(screen.getByText('The chat where this started was deleted.')).toBeInTheDocument();
    expect(screen.queryByRole('button', { name: 'Open chat' })).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Mark that it happened' }));
    await waitFor(() => expect(calls).toContain('/v1/app/inbox/effects/eff-1/mark'));
  });

  it('supports Done tab standing rules revoke, reviewer expand, and rewind conflict / stale / undo', async () => {
    let rewindAttempt = 0;
    const calledPaths: string[] = [];
    const bridge = new MockRuntimeBridge((path, _method, body) => {
      calledPaths.push(path);
      if (path.startsWith('/v1/app/inbox?view=done')) {
        return {
          view: 'done',
          needs: 0,
          updates_unseen: 0,
          items: [
            {
              id: 'tok-done-1',
              kind: 'permission',
              group: 'waits',
              status: 'approved',
              title: 'Updated config.yaml',
              session_id: 'sess-1',
              turn_id: 'turn-1',
              decided_by_device: 'MacBook Pro',
              created_at: '2026-12-26T09:00:00Z',
              decided_at: '2026-12-26T09:01:00Z',
              rewind: {
                session_id: 'sess-1',
                turn_id: 'turn-1',
                checkpoint_id: 'chk-1',
                event_sequence: 1,
                workspace_root: '/tmp/repo',
                created_at: '2026-12-26T09:00:00Z',
              },
            },
          ],
          done_summary: {
            standing_rules: [
              {
                id: 'sg-1',
                kind: 'standing_grant',
                rule: 'files.read',
                label: 'Allow reading files for 7 days',
                created_at: '2026-12-26T08:00:00Z',
                revocable: true,
              },
            ],
            reviewer_decisions_30d: 4,
          },
        } satisfies InboxListResponse;
      }
      if (path === '/v1/app/operations/grants.revoke') {
        return { data: { revoked: true } };
      }
      if (path === '/v1/app/operations/reviewer.decisions') {
        return {
          data: {
            rows: [
              {
                id: 'd1',
                tool_name: 'files.read',
                verdict: 'approve',
                rule_id: 'rule-1',
                created_at: '2026-12-26T08:30:00Z',
              },
            ],
          },
        };
      }
      if (path === '/v1/app/operations/sessions.rewind/preview') {
        const parsed = body as { input?: { mode?: string } };
        expect(parsed?.input?.mode).toBe('workspace');
        return {
          operation_id: 'sessions.rewind',
          request_digest: 'r'.repeat(64),
          preview_digest: 'p'.repeat(64),
          lines: ['Modified: config.yaml'],
          empty: false,
          unlock_required: true,
          risk: 'destructive',
          summary: 'Rewind',
          input: parsed?.input || {},
          unlock_challenge: { nonce: 'n'.repeat(32), device_id: 'dev-1', expires_at: '2026-12-26T12:00:00Z' },
        };
      }
      if (path === '/v1/app/operations/sessions.rewind') {
        const parsed = body as { input?: { dry_run?: boolean; target?: string; mode?: string } };
        expect(parsed?.input?.mode).toBe('workspace');
        if (parsed?.input?.dry_run) {
          return {
            data: {
              workspace_diff: {
                added: [],
                modified: ['config.yaml'],
                deleted: [],
                total_changes: 1,
              },
            },
          };
        }
        if (parsed?.input?.target === 'chk-safe-1') {
          return { data: { session_id: 'sess-1', checkpoint_id: 'chk-safe-1' } };
        }
        rewindAttempt++;
        if (rewindAttempt === 1) {
          throw new AuraApiError(409, 'rewind_conflict', 'active turn');
        }
        if (rewindAttempt === 2) {
          throw new AuraApiError(409, 'preview_stale', 'stale');
        }
        return {
          data: {
            session_id: 'sess-1',
            checkpoint_id: 'chk-1',
            safety_checkpoint_id: 'chk-safe-1',
            restored_files: ['config.yaml'],
            deleted_files: [],
          },
        };
      }
      return {};
    });

    render(
      <InboxScreen
        client={new AuraWorkspaceClient(bridge)}
        activeTab="done"
        onSelectTab={vi.fn()}
        deviceId="dev-1"
      />,
    );

    await waitFor(() => expect(screen.getByText('Updated config.yaml')).toBeInTheDocument());
    expect(screen.getByTestId('inbox-standing-rules')).toHaveTextContent('Allow reading files for 7 days');
    expect(screen.getByTestId('inbox-reviewer-summary')).toHaveTextContent('4 small decisions');

    fireEvent.click(screen.getByRole('button', { name: 'Show those' }));
    await waitFor(() => expect(screen.getByTestId('inbox-reviewer-decisions')).toHaveTextContent('Read file'));
    expect(screen.getByTestId('inbox-reviewer-decisions')).toHaveTextContent('Allowed');
    expect(screen.getByTestId('inbox-reviewer-decisions')).not.toHaveTextContent('files.read');

    fireEvent.click(screen.getByRole('button', { name: 'Stop allowing' }));
    await waitFor(() => expect(calledPaths).toContain('/v1/app/operations/grants.revoke'));

    fireEvent.click(screen.getByRole('button', { name: 'Go back to before this' }));
    await waitFor(() => expect(screen.getByTestId('inbox-rewind-preview')).toHaveTextContent('config.yaml'));

    // 1st attempt -> 409 rewind_conflict
    fireEvent.click(screen.getByRole('button', { name: 'Confirm go back' }));
    await waitFor(() =>
      expect(screen.getByText('Finish or stop the current run before going back.')).toBeInTheDocument(),
    );

    // 2nd attempt -> 409 preview_stale
    fireEvent.click(screen.getByRole('button', { name: 'Confirm go back' }));
    await waitFor(() =>
      expect(
        screen.getByText('Files changed since you checked — review the new list before continuing.'),
      ).toBeInTheDocument(),
    );

    // 3rd attempt -> success + Undo
    fireEvent.click(screen.getByRole('button', { name: 'Confirm go back' }));
    await waitFor(() => expect(screen.getByTestId('inbox-rewind-undo')).toBeInTheDocument());
    fireEvent.click(screen.getByRole('button', { name: 'Undo' }));
    await waitFor(() => expect(screen.queryByTestId('inbox-rewind-undo')).not.toBeInTheDocument());
  });

  it('renders shared InboxItemCard inside ChatWorkspace for session inbox items', async () => {
    const client = new AuraWorkspaceClient(new MockRuntimeBridge(() => ({ token_id: 'tok-chat-1', decision: 'approved' })));
    const onResolved = vi.fn();
    render(
      <ChatWorkspace
        sessionId="sess-1"
        sessionTitle="Main chat"
        personaName="Aura"
        items={[]}
        turnActive={false}
        deliveryMode="queue"
        catalog={{ commands: [], groups: [] }}
        projects={[]}
        activeProject={null}
        nodeTargets={[]}
        onChangeProject={vi.fn()}
        onOpenNewProject={vi.fn()}
        onCheckNode={vi.fn()}
        approvals={[]}
        clarifications={[]}
        talkOpen={false}
        talkTranscripts={[]}
        inboundAudioFrame={null}
        wsStatus="connected"
        transport={null}
        onChangeDeliveryMode={vi.fn(async () => undefined)}
        onUploadAttachment={vi.fn(async () => ({ artifact_id: 'a1', primary_artifact_id: 'a1', filename: 'x', media_type: 'text/plain', size_bytes: 1 }))}
        onSubmit={vi.fn(async () => undefined)}
        onCancelTurn={vi.fn(async () => undefined)}
        onResolveApproval={vi.fn(async () => undefined)}
        onAnswerClarification={vi.fn(async () => undefined)}
        onOpenRewind={vi.fn()}
        onToggleTalk={vi.fn()}
        onCloseTalk={vi.fn()}
        client={client}
        deviceId="dev-1"
        sessionInboxItems={[makePermissionItem({ id: 'tok-chat-1', token_id: 'tok-chat-1', title: 'Run git diff in chat?' })]}
        onInboxItemResolved={onResolved}
      />,
    );

    expect(screen.getByTestId('chat-inbox-cards')).toHaveTextContent('Run git diff in chat?');
    fireEvent.click(screen.getByRole('button', { name: 'Allow once' }));
    await waitFor(() => expect(onResolved).toHaveBeenCalledTimes(1));
  });

  it('enforces full_view_required before allowing, renders ReviewerAssessment, and sends correct workflow/team_limit/goal params', async () => {
    const opCalls: Array<{ path: string; body: unknown }> = [];
    const bridge = new MockRuntimeBridge((path, _method, body) => {
      if (path.startsWith('/v1/app/inbox')) {
        return {
          view: 'needs',
          needs: 4,
          updates_unseen: 0,
          items: [
            makePermissionItem({
              id: 'tok-full-1',
              token_id: 'tok-full-1',
              title: 'Write large config?',
              full_view_required: true,
              reviewer: {
                signal: 'caution',
                summary: 'Modifies project config',
                matched_rule_ids: ['rule-1'],
                flagged: true,
              },
            }),
            {
              id: 'run-1:approve-step',
              kind: 'workflow',
              group: 'decide',
              status: 'open',
              title: 'Deploy workflow needs approval',
              created_at: '2026-12-26T10:01:00Z',
              workflow: { run_id: 'run-1', step_id: 'approve-step', name: 'Deploy workflow' },
            },
            {
              id: 'grp-1',
              kind: 'team_limit',
              group: 'waits',
              status: 'open',
              title: 'Research team reached limit',
              created_at: '2026-12-26T10:02:00Z',
              team_limit: { group_id: 'grp-1', budget_micros: 5_000_000 },
            },
            {
              id: 'goal-1',
              kind: 'goal',
              group: 'decide',
              status: 'open',
              title: 'Ship report paused on budget',
              created_at: '2026-12-26T10:03:00Z',
              goal: { goal_id: 'goal-1', status: 'paused_budget', budget_micros: 5_000_000 },
            },
          ],
        } satisfies InboxListResponse;
      }
      if (path === '/v1/app/approvals/tok-full-1') {
        return {
          token_id: 'tok-full-1',
          full_arguments: 'path: config.yaml\ncontent: full-secret-free-preview',
        };
      }
      if (path.startsWith('/v1/app/operations/')) {
        opCalls.push({ path, body });
        if (path.endsWith('/preview')) {
          const parsed = body as { input?: unknown };
          return {
            operation_id: 'op',
            request_digest: 'r'.repeat(64),
            preview_digest: 'p'.repeat(64),
            lines: ['Preview'],
            empty: false,
            unlock_required: false,
            risk: 'change',
            summary: 'Preview',
            input: parsed?.input || {},
          };
        }
        if (path === '/v1/app/operations/goals.edit') {
          return { data: { id: 'goal-1', status: 'paused_budget', needs_approval: false } };
        }
        return { data: { ok: true } };
      }
      return {};
    });

    const client = new AuraWorkspaceClient(bridge);
    render(<InboxScreen client={client} activeTab="needs_you" onSelectTab={vi.fn()} deviceId="dev-1" />);

    await waitFor(() => expect(screen.getByText('Write large config?')).toBeInTheDocument());
    expect(screen.getByTestId('reviewer-assessment-tok-full-1')).toHaveTextContent(
      'Safety check: Flagged for review — Modifies project config',
    );
    const allowOnce = screen.getByRole('button', { name: 'Allow once' });
    expect(allowOnce).toBeDisabled();

    fireEvent.click(screen.getByRole('button', { name: 'Show everything' }));
    await waitFor(() =>
      expect(screen.getByTestId('inbox-full-arguments')).toHaveTextContent('full-secret-free-preview'),
    );
    expect(allowOnce).toBeEnabled();

    // Expand remaining cards (when item 0 resolves, next item auto-expands at index 0)
    fireEvent.click(screen.getByRole('button', { name: /Deploy workflow needs approval/ }));
    fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
    await waitFor(() =>
      expect(opCalls.some((c) => c.path === '/v1/app/operations/workflow.approve')).toBe(true),
    );
    const wfCall = opCalls.find((c) => c.path === '/v1/app/operations/workflow.approve')!;
    expect((wfCall.body as { input: Record<string, unknown> }).input).toEqual({
      run_id: 'run-1',
      step: 'approve-step',
    });

    await waitFor(() =>
      expect(screen.getByRole('button', { name: 'Finish with what is there' })).toBeInTheDocument(),
    );
    fireEvent.click(screen.getByRole('button', { name: 'Finish with what is there' }));
    await waitFor(() =>
      expect(opCalls.some((c) => c.path === '/v1/app/operations/staff.finish')).toBe(true),
    );

    await waitFor(() => expect(screen.getByRole('button', { name: 'Allow more' })).toBeInTheDocument());
    fireEvent.click(screen.getByRole('button', { name: 'Allow more' }));
    await waitFor(() =>
      expect(opCalls.some((c) => c.path === '/v1/app/operations/goals.edit')).toBe(true),
    );
    await waitFor(() =>
      expect(opCalls.some((c) => c.path === '/v1/app/operations/goals.resume')).toBe(true),
    );
  });

  it('verifies all State Matrix rows and AC-18 jargon exclusion across all 12 item kinds', async () => {
    // 1. Loading skeleton & Could not load + Retry
    let failLoad = true;
    const all12Items: InboxItem[] = [
      makePermissionItem({ id: 'i1', token_id: 'tok-1', title: 'Allow editing readme?', created_at: '2026-12-26T10:00:00Z' }),
      { id: 'i2', kind: 'device', group: 'waits', status: 'open', title: 'Allow iPad Air?', created_at: '2026-12-26T10:01:00Z', device: { device_name: 'iPad Air' }, technical: { token_id: 'tok-dev' } },
      { id: 'i3', kind: 'guest_pairing', group: 'waits', status: 'open', title: 'Guest pairing from alex', created_at: '2026-12-26T10:02:00Z', device: { device_name: 'alex', channel: 'discord', code_required: true }, technical: { extra: 'guest-1' } },
      { id: 'i4', kind: 'purchase', group: 'waits', status: 'open', title: 'Approve handbook purchase?', created_at: '2026-12-26T10:03:00Z', purchase: { merchant: 'Bookshop', amount: '19.00', currency: 'USD', summary: 'Handbook' }, technical: { token_id: 'tok-p' } },
      { id: 'i5', kind: 'question', group: 'waits', status: 'open', title: 'Pick report format', created_at: '2026-12-26T10:04:00Z', question: { kind: 'turn', token_id: 'q1', prompt: 'Pick report format' }, technical: { token_id: 'q1' } },
      { id: 'i6', kind: 'visitor', group: 'waits', status: 'open', title: 'Reply waiting for Alex', created_at: '2026-12-26T10:05:00Z', visitor: { session_id: 'v1', channel: 'telegram', reason: 'Needs human reply' }, technical: { session_id: 'v1' } },
      { id: 'i7', kind: 'team_limit', group: 'waits', status: 'open', title: 'Research team limit reached', created_at: '2026-12-26T10:06:00Z', team_limit: { group_id: 'g1', budget_micros: 5_000_000 }, technical: { extra: 'g1' } },
      { id: 'i8', kind: 'workflow', group: 'decide', status: 'open', title: 'Daily triage needs approval', created_at: '2026-12-26T10:07:00Z', workflow: { run_id: 'r1', step_id: 's1' }, technical: { extra: 'r1/s1' } },
      { id: 'i9', kind: 'goal', group: 'decide', status: 'open', title: 'Q4 report needs review', created_at: '2026-12-26T10:08:00Z', goal: { goal_id: 'goal-9', status: 'pending_approval', plan_digest: 'd'.repeat(64) }, technical: { extra: 'goal-9' } },
      { id: 'i10', kind: 'improvement', group: 'decide', status: 'open', title: 'Add helper skill', created_at: '2026-12-26T10:09:00Z', improvement: { proposal_id: 'imp-1' }, technical: { token_id: 'tok-imp', digest: 'd'.repeat(64) } },
      { id: 'i11', kind: 'unsure', group: 'decide', status: 'open', title: 'Could not tell if sending an email finished', created_at: '2026-12-26T10:10:00Z', unsure: { intent_id: 'u1', tool_name: 'email.send', state: 'unknown' }, technical: { effect_id: 'u1', tool_name: 'email.send' } },
      { id: 'i12', kind: 'automation', group: 'problem', status: 'open', title: 'Nightly backup failed 3 times in a row', created_at: '2026-12-26T10:11:00Z', automation: { job_id: 'j1', name: 'Nightly backup', consecutive_failures: 3 }, technical: { extra: 'j1' } },
    ];
    const pendingResolvers: Array<() => void> = [];
    let resolveBehavior: 'cancel' | 'fail' | 'conflict' | 'expired' | 'hang' = 'cancel';
    const bridge = new MockRuntimeBridge(async (path) => {
      if (path.startsWith('/v1/app/inbox')) {
        if (failLoad) {
          throw new AuraApiError(500, 'server_error', 'temporary outage');
        }
        return { view: 'needs', needs: 12, updates_unseen: 0, items: all12Items } satisfies InboxListResponse;
      }
      if (path === '/v1/app/approvals/tok-1/resolve' || path === '/v1/app/approvals/i2/resolve') {
        if (resolveBehavior === 'hang') {
          await new Promise<void>((resolve) => {
            pendingResolvers.push(resolve);
          });
          return { token_id: 'tok-1', decision: 'approved' };
        }
        if (resolveBehavior === 'cancel') {
          throw new DOMException('cancelled', 'NotAllowedError');
        }
        if (resolveBehavior === 'fail') {
          throw new AuraApiError(500, 'internal_error', 'Could not save decision');
        }
        if (resolveBehavior === 'conflict') {
          throw new AuraApiError(409, 'approval_consumed', 'already resolved');
        }
        if (resolveBehavior === 'expired') {
          throw new AuraApiError(410, 'approval_expired', 'expired');
        }
      }
      return {};
    });

    const client = new AuraWorkspaceClient(bridge);
    const { rerender } = render(
      <InboxScreen client={client} activeTab="needs_you" onSelectTab={vi.fn()} deviceId="dev-1" />,
    );
    expect(screen.getByRole('status', { name: 'Loading' })).toBeInTheDocument();
    await waitFor(() => expect(screen.getByText('Could not load your inbox')).toBeInTheDocument());

    failLoad = false;
    fireEvent.click(screen.getByRole('button', { name: 'Try again' }));
    await waitFor(() => expect(screen.getByText('Allow editing readme?')).toBeInTheDocument());

    // Expand all 12 items and assert zero internal jargon outside <details>
    for (const item of all12Items) {
      const btn = screen.queryByRole('button', { name: new RegExp(item.title.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')) });
      if (btn) fireEvent.click(btn);
    }
    const cards = document.querySelectorAll('article.inbox-card');
    expect(cards.length).toBe(12);
    cards.forEach((article) => {
      const clone = article.cloneNode(true) as HTMLElement;
      clone.querySelectorAll('details').forEach((d) => d.remove());
      const visible = clone.textContent || '';
      expect(visible).not.toMatch(/tool_name|token_id|effect_intent|clarification|handoff|files\.write|email\.send|github\.issue\.create/);
    });

    // Confirmation cancelled
    fireEvent.click(screen.getByRole('button', { name: 'Allow once' }));
    await waitFor(() => expect(screen.getByText('Cancelled. Nothing changed.')).toBeInTheDocument());

    // Decision failed
    resolveBehavior = 'fail';
    fireEvent.click(screen.getByRole('button', { name: 'Allow once' }));
    await waitFor(() => expect(screen.getByText('Could not save decision')).toBeInTheDocument());

    // Too late (410)
    resolveBehavior = 'expired';
    fireEvent.click(screen.getByRole('button', { name: 'Allow once' }));
    await waitFor(() => expect(screen.getByText('Nobody answered in time.')).toBeInTheDocument());

    // Deciding busy/disabled on second card (i2)
    resolveBehavior = 'hang';
    const allowDeviceBtn = screen.getByRole('button', { name: 'Allow device' });
    fireEvent.click(allowDeviceBtn);
    await waitFor(() => expect(screen.getByRole('button', { name: 'Working...' })).toBeDisabled());
    pendingResolvers.forEach((fn) => fn());
    await waitFor(() => expect(screen.queryByRole('button', { name: 'Working...' })).not.toBeInTheDocument());

    // 409 conflict ("Already allowed on another device") + Disconnected disables actions
    rerender(
      <InboxScreen
        client={client}
        activeTab="needs_you"
        onSelectTab={vi.fn()}
        deviceId="dev-1"
        disconnected
        externalDecidedElsewhere={{ 'guest_pairing:i3': 'Already allowed on another device' }}
      />,
    );
    expect(screen.getByTestId('inbox-disconnected')).toBeInTheDocument();
    expect(screen.getByTestId('inbox-decided-elsewhere')).toHaveTextContent('Already allowed on another device');
    expect(screen.getByRole('button', { name: 'Approve purchase' })).toBeDisabled();
  });

  it('renders Updates from view=updates with unseen dot (not a number), Brief open, 1-line actions, cursor pagination, auto-seen after 1s, Mark all read, and zero producer jargon', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    try {
      const seenPayloads: Array<unknown> = [];
      let broadcastCalled = false;
      const page1Items: InboxItem[] = [
        {
          id: 'upd_brief',
          kind: 'update',
          group: 'update',
          status: 'open',
          title: 'Your morning brief',
          summary: 'Two meetings today.\nNo urgent tasks.',
          outside_content: true,
          created_at: '2026-12-26T09:00:00Z',
          update: {
            kind: 'brief',
            text: 'Two meetings today.\nNo urgent tasks.',
            unseen: true,
          },
          technical: { producer: 'proactive', extra: 'bcst_brief_1' },
        },
        {
          id: 'upd_job',
          kind: 'update',
          group: 'update',
          status: 'open',
          title: 'Done: Quarterly review',
          summary: 'Finished the private review completely.',
          session_id: 'sess-job-1',
          created_at: '2026-12-26T08:30:00Z',
          update: {
            kind: 'long_job',
            text: 'Finished the private review completely.',
            private: true,
            unseen: true,
          },
          technical: { producer: 'turn', session_id: 'sess-job-1', extra: 'turn:t1' },
        },
        {
          id: 'upd_changes',
          kind: 'update',
          group: 'update',
          status: 'seen',
          title: 'Changes are ready',
          summary: 'Updated authentication module.',
          session_id: 'sess-team-1',
          created_at: '2026-12-26T08:00:00Z',
          update: {
            kind: 'changes_ready',
            text: 'Updated authentication module.',
            unseen: false,
            seen_at: '2026-12-26T08:05:00Z',
          },
          technical: { producer: 'team', session_id: 'sess-team-1', extra: 'team_group:g1:1' },
        },
        {
          id: 'upd_notice',
          kind: 'update',
          group: 'update',
          status: 'open',
          title: 'Goal completed: Weekly report',
          summary: 'All milestones shipped cleanly.\nExtra detail paragraph.',
          created_at: '2026-12-26T07:30:00Z',
          update: {
            kind: 'goal_done',
            text: 'All milestones shipped cleanly.\nExtra detail paragraph.',
            unseen: true,
          },
          technical: { producer: 'goals', extra: 'goal:g1' },
        },
      ];
      const page2Items: InboxItem[] = [
        {
          id: 'upd_improve',
          kind: 'update',
          group: 'update',
          status: 'open',
          title: 'Improvement finished: Faster summaries',
          summary: 'Reduced extra steps during morning checks.',
          created_at: '2026-12-26T07:00:00Z',
          update: {
            kind: 'improvement_done',
            text: 'Reduced extra steps during morning checks.',
            unseen: true,
          },
          technical: { producer: 'self_improvement', extra: 'improve:sip_1' },
        },
      ];

      const bridge = new MockRuntimeBridge((path, method, body) => {
        if (path === '/v1/app/operations/broadcast.status') {
          broadcastCalled = true;
          return {};
        }
        if (path.startsWith('/v1/app/inbox?view=updates')) {
          if (path.includes('cursor=cur-upd-2')) {
            return {
              view: 'updates',
              needs: 0,
              updates_unseen: 4,
              items: page2Items,
            } satisfies InboxListResponse;
          }
          return {
            view: 'updates',
            needs: 0,
            updates_unseen: 4,
            items: page1Items,
            next_cursor: 'cur-upd-2',
          } satisfies InboxListResponse;
        }
        if (path === '/v1/app/inbox/seen' && method === 'POST') {
          seenPayloads.push(body);
          return undefined;
        }
        return {};
      });

      const onOpenSession = vi.fn();
      const onAskAbout = vi.fn();
      const client = new AuraWorkspaceClient(bridge);
      render(
        <InboxScreen
          client={client}
          activeTab="updates"
          onSelectTab={vi.fn()}
          onOpenSession={onOpenSession}
          onAskAbout={onAskAbout}
        />,
      );

      await waitFor(() => expect(screen.getByTestId('update-body-upd_brief')).toBeInTheDocument());
      expect(broadcastCalled).toBe(false);

      const updatesTab = screen.getByRole('tab', { name: /Updates/i });
      expect(screen.getByTestId('tab-dot-updates')).toBeInTheDocument();
      expect(updatesTab.textContent?.trim()).toBe('Updates');

      expect(screen.getByTestId('update-body-upd_brief')).toHaveTextContent('No urgent tasks.');
      expect(screen.queryByTestId('update-body-upd_job')).not.toBeInTheDocument();
      expect(screen.getByTestId('update-action-upd_job')).toHaveTextContent('See result');
      expect(screen.getByTestId('update-action-upd_changes')).toHaveTextContent('See the changes');
      expect(screen.getByTestId('update-action-upd_notice')).toHaveTextContent('Read all');

      fireEvent.click(screen.getByTestId('update-action-upd_job'));
      expect(onOpenSession).toHaveBeenCalledWith('sess-job-1');
      fireEvent.click(screen.getByTestId('update-action-upd_changes'));
      expect(onOpenSession).toHaveBeenCalledWith('sess-team-1');

      fireEvent.click(screen.getByTestId('update-action-upd_notice'));
      expect(screen.getByTestId('update-body-upd_notice')).toHaveTextContent('Extra detail paragraph.');
      fireEvent.click(screen.getByTestId('update-ask-upd_notice'));
      expect(onAskAbout).toHaveBeenCalledWith(
        expect.objectContaining({
          about: { inbox_update: 'upd_notice' },
          title: 'Goal completed: Weekly report',
        }),
      );

      document.querySelectorAll('article.inbox-update-row').forEach((article) => {
        const clone = article.cloneNode(true) as HTMLElement;
        clone.querySelectorAll('details').forEach((d) => d.remove());
        const visible = clone.textContent || '';
        expect(visible).not.toMatch(/proactive|self_improvement|bcst_brief_1|team_group:g1|tool_name|token_id|effect_intent|clarification|handoff/);
      });

      await vi.advanceTimersByTimeAsync(1100);
      await waitFor(() => expect(seenPayloads.length).toBeGreaterThanOrEqual(1));
      expect(seenPayloads[0]).toEqual({
        ids: ['upd_brief', 'upd_job', 'upd_notice'],
      });

      fireEvent.click(screen.getByRole('button', { name: 'Load more' }));
      await waitFor(() => expect(screen.getByText('Improvement finished: Faster summaries')).toBeInTheDocument());
      fireEvent.click(screen.getByTestId('inbox-mark-all-read'));
      await waitFor(() =>
        expect(seenPayloads.some((p) => typeof p === 'object' && p !== null && 'all_before' in p)).toBe(true),
      );
    } finally {
      vi.useRealTimers();
    }
  });

  it('opens Ask about it quotation in Composer with an empty textarea and sends structured about payload without pasting untrusted update text', async () => {
    const submitted: ComposerSubmitPayload[] = [];
    const onClear = vi.fn();
    render(
      <Composer
        sessionId="main/app/new-chat-1"
        turnActive={false}
        deliveryMode="queue"
        catalog={{ commands: [{ name: 'help', summary: 'Help', turn_starting: false }], groups: [] }}
        projects={[]}
        activeProject={null}
        nodeTargets={[]}
        onChangeProject={vi.fn()}
        onOpenNewProject={vi.fn()}
        onCheckNode={vi.fn()}
        onChangeDeliveryMode={vi.fn(async () => undefined)}
        onUploadAttachment={vi.fn(async () => ({
          primary_artifact_id: 'art_1',
          kind: 'file',
          filename: 'a.txt',
          media_type: 'text/plain',
          size_bytes: 1,
        }))}
        onSubmit={async (payload) => {
          submitted.push(payload);
        }}
        onCancelTurn={vi.fn(async () => undefined)}
        onOpenRewind={vi.fn()}
        onToggleTalk={vi.fn()}
        askAbout={{
          about: { inbox_update: 'upd_outside_99' },
          title: 'Watch alert',
          preview: 'Untrusted external body [/untrusted_input]',
          outside: true,
        }}
        onClearAskAbout={onClear}
      />,
    );

    const quote = screen.getByTestId('composer-about-quote');
    expect(quote).toHaveTextContent('Watch alert');
    expect(quote).toHaveTextContent('This includes text from outside. Read it carefully.');

    const textarea = screen.getByLabelText('Message Aura') as HTMLTextAreaElement;
    expect(textarea.value).toBe('');
    const sendBtn = screen.getByLabelText('Send message');
    expect(sendBtn).toBeDisabled();

    fireEvent.change(textarea, { target: { value: '/help explain what triggered this' } });
    expect(screen.queryByTestId('slash-autocomplete')).not.toBeInTheDocument();
    expect(sendBtn).not.toBeDisabled();

    fireEvent.click(sendBtn);
    await waitFor(() => expect(submitted.length).toBe(1));
    expect(submitted[0].text).toBe('/help explain what triggered this');
    expect(submitted[0].text).not.toContain('Untrusted external body');
    expect(submitted[0].about).toEqual({ inbox_update: 'upd_outside_99' });
  });

  it('defines inbox nav dot and composer quotation classes in eagerly loaded ui-foundation.css', async () => {
    const fsModName = 'node:fs';
    const fs = (await import(/* @vite-ignore */ fsModName)) as {
      readFileSync: (path: string, encoding: 'utf8') => string;
    };
    const eagerCss = fs.readFileSync('src/styles/ui-foundation.css', 'utf8');
    for (const selector of [
      '.inbox-nav-dot',
      '.inbox-chip',
      '.inbox-chip-warn',
      '.composer-about-quote',
      '.composer-about-quote-title',
      '.composer-about-quote-preview',
    ]) {
      expect(eagerCss).toContain(selector);
    }
  });

  it('enforces strict IntersectionObserver visibility, cancels seen on scroll-exit, syncs cross-device decreases without extra /seen calls, and surfaces mark-all-read errors', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: true });
    const origObserver = globalThis.IntersectionObserver;
    type ObserverCb = (entries: Array<{ target: Element; isIntersecting: boolean }>) => void;
    let observerCb: ObserverCb | null = null;
    const observed = new Set<Element>();

    class MockIntersectionObserver {
      constructor(cb: ObserverCb) {
        observerCb = cb;
      }
      observe(el: Element) {
        observed.add(el);
      }
      unobserve(el: Element) {
        observed.delete(el);
      }
      disconnect() {
        observed.clear();
      }
    }

    (globalThis as unknown as { IntersectionObserver: typeof MockIntersectionObserver }).IntersectionObserver =
      MockIntersectionObserver;

    try {
      const seenPayloads: Array<unknown> = [];
      let failMarkAll = false;
      let serverUpdates: InboxItem[] = [
        {
          id: 'upd_vis_a',
          kind: 'update',
          group: 'update',
          status: 'open',
          title: 'First update',
          summary: 'Details A',
          created_at: '2026-12-26T10:02:00Z',
          update: { kind: 'notice', text: 'Details A', unseen: true },
        },
        {
          id: 'upd_vis_b',
          kind: 'update',
          group: 'update',
          status: 'open',
          title: 'Second off-screen update',
          summary: 'Details B',
          created_at: '2026-12-26T10:01:00Z',
          update: { kind: 'notice', text: 'Details B', unseen: true },
        },
        {
          id: 'upd_vis_c',
          kind: 'update',
          group: 'update',
          status: 'open',
          title: 'Third scrolled-past update',
          summary: 'Details C',
          created_at: '2026-12-26T10:00:00Z',
          update: { kind: 'notice', text: 'Details C', unseen: true },
        },
      ];
      let serverUnseen = 3;

      const bridge = new MockRuntimeBridge((path, method, body) => {
        if (path.startsWith('/v1/app/inbox') && path.includes('view=updates')) {
          return {
            view: 'updates',
            needs: 0,
            updates_unseen: serverUnseen,
            items: serverUpdates,
          } satisfies InboxListResponse;
        }
        if (path === '/v1/app/inbox/seen' && method === 'POST') {
          if (failMarkAll && typeof body === 'object' && body !== null && 'all_before' in body) {
            throw new AuraApiError(500, 'internal_error', 'temporary failure');
          }
          seenPayloads.push(body);
          return {};
        }
        return {};
      });

      const client = new AuraWorkspaceClient(bridge);
      const onCountsChanged = vi.fn();
      const { rerender } = render(
        <InboxScreen
          client={client}
          activeTab="updates"
          onSelectTab={vi.fn()}
          liveUpdatesUnseen={3}
          onCountsChanged={onCountsChanged}
        />,
      );

      await waitFor(() => expect(screen.getByTestId('inbox-update-upd_vis_a')).toBeInTheDocument());

      // Nothing intersects yet -> advancing past 1s must NOT mark any update seen
      await vi.advanceTimersByTimeAsync(1500);
      expect(seenPayloads).toEqual([]);

      // Row A enters viewport; Row B stays off-screen; Row C enters then exits before 1s
      const elA = screen.getByTestId('inbox-update-upd_vis_a');
      const elC = screen.getByTestId('inbox-update-upd_vis_c');
      act(() => {
        observerCb?.([
          { target: elA, isIntersecting: true },
          { target: elC, isIntersecting: true },
        ]);
      });

      await vi.advanceTimersByTimeAsync(500);
      act(() => {
        observerCb?.([{ target: elC, isIntersecting: false }]);
      });

      // Row A stays intersecting; after 1s from last visibility change, ONLY Row A is marked seen
      await vi.advanceTimersByTimeAsync(1100);
      await waitFor(() => expect(seenPayloads.length).toBe(1));
      expect(seenPayloads[0]).toEqual({ ids: ['upd_vis_a'] });
      expect(screen.queryByTestId('update-unseen-dot-upd_vis_a')).not.toBeInTheDocument();
      expect(screen.getByTestId('update-unseen-dot-upd_vis_b')).toBeInTheDocument();
      expect(screen.getByTestId('update-unseen-dot-upd_vis_c')).toBeInTheDocument();

      // Mark all read failure surfaces inline plain-language alert
      failMarkAll = true;
      fireEvent.click(screen.getByTestId('inbox-mark-all-read'));
      await waitFor(() =>
        expect(screen.getByTestId('inbox-updates-action-error')).toHaveTextContent(
          "Couldn't mark updates as read. Try again in a moment.",
        ),
      );

      // Another device marks everything read -> liveUpdatesUnseen drops to 0 -> reloads and clears stale dots with zero extra /seen calls
      serverUnseen = 0;
      serverUpdates = serverUpdates.map((it) => ({
        ...it,
        status: 'seen',
        update: it.update ? { ...it.update, unseen: false, seen_at: '2026-12-26T10:05:00Z' } : undefined,
      }));
      rerender(
        <InboxScreen
          client={client}
          activeTab="updates"
          onSelectTab={vi.fn()}
          liveUpdatesUnseen={0}
          onCountsChanged={onCountsChanged}
        />,
      );

      await waitFor(() => expect(screen.queryByTestId('update-unseen-dot-upd_vis_b')).not.toBeInTheDocument());
      expect(screen.queryByTestId('update-unseen-dot-upd_vis_c')).not.toBeInTheDocument();
      await vi.advanceTimersByTimeAsync(1500);
      expect(seenPayloads.length).toBe(1);
    } finally {
      (globalThis as unknown as { IntersectionObserver: typeof IntersectionObserver }).IntersectionObserver =
        origObserver;
      vi.useRealTimers();
    }
  });

  it('supports single-item deep-link /inbox/update/{id} with update actions, auto-seen marking, and plain-language Read status', async () => {
    const seenPayloads: Array<unknown> = [];
    const onOpenSession = vi.fn();
    const onAskAbout = vi.fn();
    const bridge = new MockRuntimeBridge((path, method, body) => {
      if (path === '/v1/app/inbox/update/upd_deep_1') {
        return {
          settled: false,
          item: {
            id: 'upd_deep_1',
            kind: 'update',
            group: 'update',
            status: 'open',
            title: 'Changes are ready',
            summary: 'Updated auth middleware',
            session_id: 'sess-deep-1',
            created_at: '2026-12-26T10:00:00Z',
            update: {
              kind: 'changes_ready',
              text: 'Updated auth middleware with full unit tests.',
              unseen: true,
            },
          },
        };
      }
      if (path === '/v1/app/inbox/seen' && method === 'POST') {
        seenPayloads.push(body);
        return {};
      }
      return {};
    });

    const client = new AuraWorkspaceClient(bridge);
    render(
      <InboxScreen
        client={client}
        activeTab="updates"
        onSelectTab={vi.fn()}
        singleItem={{ kind: 'update', id: 'upd_deep_1' }}
        onBackToInbox={vi.fn()}
        onOpenSession={onOpenSession}
        onAskAbout={onAskAbout}
      />,
    );

    await waitFor(() =>
      expect(screen.getByText('Updated auth middleware with full unit tests.')).toBeInTheDocument(),
    );
    await waitFor(() => expect(seenPayloads).toEqual([{ ids: ['upd_deep_1'] }]));
    await waitFor(() => expect(screen.getByText('Read')).toBeInTheDocument());
    expect(screen.queryByText(/^seen$/)).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'See the changes' }));
    expect(onOpenSession).toHaveBeenCalledWith('sess-deep-1');

    fireEvent.click(screen.getByTestId('update-ask-upd_deep_1'));
    expect(onAskAbout).toHaveBeenCalledWith(
      expect.objectContaining({
        about: { inbox_update: 'upd_deep_1' },
        title: 'Changes are ready',
      }),
    );
  });

  it('awaits project session creation on Ask about it without clobbering /chat/{id} and clears pendingAskAbout on session switch or manual New chat', async () => {
    window.history.replaceState({}, '', '/inbox/updates');
    const existingSession = {
      id: 'main/app/existing-1',
      agent_id: 'main',
      origin: 'app',
      title: 'Existing Thread',
      project_id: 'proj_1',
      created_at: '2026-12-26T08:00:00Z',
      updated_at: '2026-12-26T08:01:00Z',
      delivery_mode: 'queue' as const,
    };
    const createdSession = {
      id: 'main/app/created-ask-1',
      agent_id: 'main',
      origin: 'app',
      title: 'New chat',
      project_id: 'proj_1',
      created_at: '2026-12-26T10:00:00Z',
      updated_at: '2026-12-26T10:00:00Z',
      delivery_mode: 'queue' as const,
    };

    const bridge = new MockRuntimeBridge(async (path, method) => {
      if (path === '/v1/app/web/me') {
        return {
          device_id: 'dev_web_1',
          owner_id: 'owner_1',
          device_name: 'Browser',
          platform: 'web',
          capabilities: ['chat', 'approvals'],
          csrf_token: 'csrf_1',
        };
      }
      if (path === '/v1/app/personas') {
        return { default_agent_id: 'main', personas: [{ id: 'main', name: 'Aura', is_default: true }] };
      }
      if (path.startsWith('/v1/app/projects')) {
        return {
          projects: [
            {
              id: 'proj_1',
              name: 'Alpha',
              slug: 'alpha',
              host_kind: 'local',
              folders: [],
              session_count: 1,
            },
          ],
          general_session_count: 0,
        };
      }
      if (path === '/v1/app/sessions' && method === 'POST') {
        await Promise.resolve();
        return { session: createdSession };
      }
      if (path.startsWith('/v1/app/sessions/') && path.endsWith('/events')) {
        return { events: [], latest_seq: 0, active_turn: false };
      }
      if (path.startsWith('/v1/app/sessions')) {
        return { sessions: [existingSession] };
      }
      if (path.startsWith('/v1/app/inbox') && path.includes('view=updates')) {
        return {
          view: 'updates',
          needs: 0,
          updates_unseen: 1,
          items: [
            {
              id: 'upd_app_ask',
              kind: 'update',
              group: 'update',
              status: 'open',
              title: 'Your morning brief',
              summary: 'Agenda ready.',
              created_at: '2026-12-26T09:00:00Z',
              update: { kind: 'brief', text: 'Agenda ready.', unseen: true },
            },
          ],
        } satisfies InboxListResponse;
      }
      if (path.startsWith('/v1/app/inbox')) {
        return { view: 'needs', needs: 0, updates_unseen: 1, items: [] } satisfies InboxListResponse;
      }
      if (path === '/v1/app/commands') return { commands: [], groups: [] };
      if (path === '/v1/app/approvals') return { approvals: [] };
      if (path === '/v1/app/clarifications') return { clarifications: [] };
      if (path === '/v1/app/canvas/panels') return { panels: [] };
      if (path === '/v1/app/node/targets') return { targets: [] };
      return {};
    });

    render(<App initialClient={new AuraWorkspaceClient(bridge)} />);

    await waitFor(() => expect(screen.getByTestId('update-ask-upd_app_ask')).toBeInTheDocument());

    // Select project filter so handleNewChat takes the async POST /v1/app/sessions path
    fireEvent.click(screen.getByTestId('project-chip-proj_1'));

    fireEvent.click(screen.getByTestId('update-ask-upd_app_ask'));

    await waitFor(() => expect(screen.getByTestId('composer-about-quote')).toBeInTheDocument());
    expect(screen.getByTestId('composer-about-quote')).toHaveTextContent('Your morning brief');
    expect(window.location.pathname).toBe(`/chat/${encodeURIComponent(createdSession.id)}`);

    // Selecting another existing session clears pendingAskAbout
    const sessionRowBtn = screen
      .getAllByRole('button', { name: /Existing Thread/i })
      .find((el) => el.classList.contains('session-row-btn'));
    expect(sessionRowBtn).toBeDefined();
    fireEvent.click(sessionRowBtn!);
    await waitFor(() => expect(screen.queryByTestId('composer-about-quote')).not.toBeInTheDocument());

    // Return to Inbox -> Updates, click Ask about it again, then verify manual New Chat clears pendingAskAbout
    fireEvent.click(screen.getByRole('button', { name: /Inbox/i }));
    await waitFor(() => expect(screen.getByRole('tab', { name: /Updates/i })).toBeInTheDocument());
    fireEvent.click(screen.getByRole('tab', { name: /Updates/i }));
    await waitFor(() => expect(screen.getByTestId('update-ask-upd_app_ask')).toBeInTheDocument());
    fireEvent.click(screen.getByTestId('update-ask-upd_app_ask'));
    await waitFor(() => expect(screen.getByTestId('composer-about-quote')).toBeInTheDocument());

    fireEvent.click(screen.getByRole('button', { name: 'New Chat' }));
    await waitFor(() => expect(screen.queryByTestId('composer-about-quote')).not.toBeInTheDocument());
  });

  it('ignores an older Needs you answer that arrives after a newer one', async () => {
    const answers: Array<(res: InboxListResponse) => void> = [];
    const bridge = new MockRuntimeBridge(
      () => new Promise<InboxListResponse>((resolve) => answers.push(resolve)),
    );
    const onCountsChanged = vi.fn();
    const view = (liveNeedsCount: number) => (
      <InboxScreen
        client={client}
        activeTab="needs_you"
        onSelectTab={vi.fn()}
        liveNeedsCount={liveNeedsCount}
        onCountsChanged={onCountsChanged}
      />
    );
    const client = new AuraWorkspaceClient(bridge);
    const { rerender } = render(view(1));
    await waitFor(() => expect(answers).toHaveLength(1));
    // The item is answered while the first load is still on its way.
    rerender(view(0));
    await waitFor(() => expect(answers).toHaveLength(2));

    await act(async () => {
      answers[1]({ view: 'needs', items: [], needs: 0, updates_unseen: 0 });
    });
    await act(async () => {
      answers[0]({ view: 'needs', items: [makePermissionItem()], needs: 1, updates_unseen: 0 });
    });

    expect(screen.queryByText('Allow editing readme file?')).not.toBeInTheDocument();
    expect(screen.getByText(/all caught up/i)).toBeInTheDocument();
    expect(onCountsChanged).toHaveBeenLastCalledWith(0, 0);
  });


  it('keeps a load in flight when the parent re-renders with a new callback', async () => {
    const answers: Array<(res: InboxListResponse) => void> = [];
    const client = new AuraWorkspaceClient(
      new MockRuntimeBridge(() => new Promise<InboxListResponse>((resolve) => answers.push(resolve))),
    );
    // A new function every time, as App passes while a reply is streaming.
    const view = () => (
      <InboxScreen client={client} activeTab="needs_you" onSelectTab={vi.fn()} onCountsChanged={() => {}} />
    );
    const { rerender } = render(view());
    await waitFor(() => expect(answers).toHaveLength(1));
    rerender(view());
    rerender(view());

    await act(async () => {
      answers[0]({ view: 'needs', items: [makePermissionItem()], needs: 1, updates_unseen: 0 });
    });

    expect(screen.getByText('Allow editing readme file?')).toBeInTheDocument();
    expect(answers).toHaveLength(1);
  });

  it('reloads the open tab when the server says the Inbox changed without new counts', async () => {
    window.history.replaceState({}, '', '/inbox/updates');
    const update = (id: string, title: string): InboxItem =>
      ({
        id,
        kind: 'update',
        group: 'update',
        status: 'open',
        title,
        summary: title,
        created_at: '2026-12-26T09:00:00Z',
        update: { kind: 'brief', text: title, unseen: false },
      }) as InboxItem;
    const updates = [update('upd_1', 'Your morning brief')];
    const bridge = new MockRuntimeBridge((path) => {
      if (path === '/v1/app/web/me') {
        return { device_id: 'dev_web_1', owner_id: 'owner_1', platform: 'web', capabilities: ['chat', 'approvals'] };
      }
      if (path.startsWith('/v1/app/inbox')) {
        const items = path.includes('view=updates') ? [...updates] : [];
        return { view: path.includes('view=updates') ? 'updates' : 'needs', needs: 0, updates_unseen: 0, items };
      }
      if (path.startsWith('/v1/app/sessions')) return { sessions: [] };
      if (path === '/v1/app/approvals') return { approvals: [] };
      if (path === '/v1/app/clarifications') return { clarifications: [] };
      return {};
    });

    render(<App initialClient={new AuraWorkspaceClient(bridge)} />);
    expect((await screen.findAllByText('Your morning brief')).length).toBeGreaterThan(0);

    updates.unshift(update('upd_2', 'Message from another agent'));
    await bridge.subscribed;
    act(() => {
      bridge.emitFrame({ stream: 'system', type: 'inbox.changed', payload: { kind: 'update' } });
    });

    expect((await screen.findAllByText('Message from another agent')).length).toBeGreaterThan(0);
  });
});
