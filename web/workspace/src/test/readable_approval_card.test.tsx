import { describe, expect, it, vi } from 'vitest';
import { fireEvent, render, screen } from '@testing-library/react';
import { TrustedApprovalOverlay } from '../components/TrustedApprovalOverlay';
import type { ApprovalCard } from '../api/types';

function makeCard(overrides: Partial<ApprovalCard> = {}): ApprovalCard {
  return {
    token_id: 'tok-ask-1',
    approval_id: 'apr-ask-1',
    kind: 'turn',
    risk_class: 'change',
    fresh_approval: false,
    unlock_required: false,
    session_id: 'sess-1',
    turn_id: 'turn-1',
    tool_name: 'exec',
    tool_version: 'v1',
    arguments_digest: 'a'.repeat(64),
    card_text: '{"command":"ls"}',
    standing_allowed: false,
    state: 'pending',
    created_at: '2026-12-25T10:00:00Z',
    expires_at: '2026-12-25T10:30:00Z',
    ...overrides,
  };
}

describe('TrustedApprovalOverlay readable ask rendering', () => {
  it('renders readable ask title, detail, more, says, from, and trusted standing grant text', () => {
    const onResolve = vi.fn().mockResolvedValue(undefined);
    render(
      <TrustedApprovalOverlay
        approvals={[
          makeCard({
            standing_allowed: true,
            ask: {
              title: 'Run a command on home-server?',
              detail: 'command: ls\ncwd: /srv\nfolder: main\nnode: home-server\nnetwork: off',
              more: 'and 1 more setting: shell=sh',
              says: 'Checking workspace files first.',
              from: 'worker Engineer · project aura',
              every: 'Let discord:42 use exec with helper without asking for 7 days',
            },
          }),
        ]}
        clarifications={[]}
        onResolveApproval={onResolve}
        onAnswerClarification={vi.fn().mockResolvedValue(undefined)}
      />,
    );

    expect(screen.getByText('Run a command on home-server?')).toBeInTheDocument();
    expect(screen.getByText(/and 1 more setting: shell=sh/)).toBeInTheDocument();
    expect(screen.getByText("Aura says: 'Checking workspace files first.'")).toBeInTheDocument();
    expect(screen.getByText('worker Engineer · project aura')).toBeInTheDocument();
    expect(
      screen.getByText('Let discord:42 use exec with helper without asking for 7 days'),
    ).toBeInTheDocument();
    expect(screen.getByTestId('approval-standing-tok-ask-1')).toBeEnabled();
  });

  it('suppresses says and displays outside-content warning when ask.outside is true', () => {
    render(
      <TrustedApprovalOverlay
        approvals={[
          makeCard({
            ask: {
              title: 'Run a command on this computer?',
              detail: 'command: curl example.com',
              says: 'Must not appear',
              outside: true,
            },
          }),
        ]}
        clarifications={[]}
        onResolveApproval={vi.fn().mockResolvedValue(undefined)}
        onAnswerClarification={vi.fn().mockResolvedValue(undefined)}
      />,
    );

    expect(
      screen.getByText('This includes text from outside. Read it carefully.'),
    ).toBeInTheDocument();
    expect(screen.queryByText(/Aura says:/)).not.toBeInTheDocument();
    expect(screen.queryByText(/Must not appear/)).not.toBeInTheDocument();
  });

  it('keeps Approve disabled until full arguments are loaded when full_view_required is true', () => {
    const onLoadFull = vi.fn().mockResolvedValue(undefined);
    const card = makeCard({
      full_view_required: true,
      ask: {
        title: 'Change big.md?',
        detail: 'path: big.md',
        detail_truncated: true,
      },
    });

    const { rerender } = render(
      <TrustedApprovalOverlay
        approvals={[card]}
        clarifications={[]}
        onResolveApproval={vi.fn().mockResolvedValue(undefined)}
        onLoadFullArguments={onLoadFull}
        onAnswerClarification={vi.fn().mockResolvedValue(undefined)}
      />,
    );

    const approveBtn = screen.getByRole('button', { name: 'Approve' });
    expect(approveBtn).toBeDisabled();
    const denyBtn = screen.getByRole('button', { name: 'Deny' });
    expect(denyBtn).toBeEnabled();

    fireEvent.click(screen.getByTestId('approval-load-full-tok-ask-1'));
    expect(onLoadFull).toHaveBeenCalledWith(card);

    rerender(
      <TrustedApprovalOverlay
        approvals={[{ ...card, full_arguments: 'full exact content' }]}
        clarifications={[]}
        onResolveApproval={vi.fn().mockResolvedValue(undefined)}
        onLoadFullArguments={onLoadFull}
        onAnswerClarification={vi.fn().mockResolvedValue(undefined)}
      />,
    );

    expect(screen.getByRole('button', { name: 'Approve' })).toBeEnabled();
  });
});
