import { fireEvent, render, screen } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { GlobeIcon } from '../components/Icons';
import {
  AttentionCard,
  Button,
  EmptyState,
  ListRow,
  LoadError,
  Skeleton,
  ViewTabs,
  WorkCard,
  type ButtonSize,
  type ButtonVariant,
  type ListRowState,
  type WorkCardCheckStatus,
  type WorkCardState,
  type WorkTaskState,
} from '../components/ui';

const THEMES: ReadonlyArray<'light' | 'dark'> = ['light', 'dark'];

describe.each(THEMES)('Shared UI foundation components (%s theme)', (theme) => {
  beforeEach(() => {
    document.documentElement.setAttribute('data-theme', theme);
    document.documentElement.setAttribute('data-palette', 'graphite');
  });

  it('renders Button across all variants, sizes, busy state, and disabled with accessible reason', async () => {
    const variants: readonly ButtonVariant[] = ['solid', 'line', 'ghost', 'danger'];
    const sizes: readonly ButtonSize[] = ['sm', 'md'];

    for (const variant of variants) {
      for (const size of sizes) {
        const onClick = vi.fn();
        const { unmount } = render(
          <Button variant={variant} size={size} onClick={onClick}>
            {`${variant}-${size}`}
          </Button>,
        );
        const btn = screen.getByRole('button', { name: `${variant}-${size}` });
        expect(btn).toBeInTheDocument();
        expect(btn).toHaveClass('ui-btn', `ui-btn-${variant}`, `ui-btn-${size}`);
        fireEvent.click(btn);
        expect(onClick).toHaveBeenCalledTimes(1);
        unmount();
      }
    }

    const busyClick = vi.fn();
    const { rerender } = render(
      <Button variant="solid" busy busyLabel="Saving..." onClick={busyClick}>
        Save
      </Button>,
    );
    const busyBtn = screen.getByRole('button', { name: 'Saving...' });
    expect(busyBtn).toHaveAttribute('aria-busy', 'true');
    expect(busyBtn).toHaveAttribute('aria-disabled', 'true');
    expect(busyBtn).toBeDisabled();
    fireEvent.click(busyBtn);
    fireEvent.click(busyBtn);
    expect(busyClick).not.toHaveBeenCalled();

    let resolvePending: (() => void) | undefined;
    const asyncClick = vi.fn(
      () =>
        new Promise<void>((resolve) => {
          resolvePending = resolve;
        }),
    );
    rerender(
      <Button variant="solid" onClick={asyncClick}>
        Run once
      </Button>,
    );
    const asyncBtn = screen.getByRole('button', { name: 'Run once' });
    fireEvent.click(asyncBtn);
    fireEvent.click(asyncBtn);
    fireEvent.keyDown(asyncBtn, { key: 'Enter' });
    fireEvent.keyDown(asyncBtn, { key: ' ' });
    expect(asyncClick).toHaveBeenCalledTimes(1);
    resolvePending?.();
    await Promise.resolve();

    let rejectPending: ((reason?: unknown) => void) | undefined;
    const failingAsyncClick = vi.fn(
      () =>
        new Promise<void>((_resolve, reject) => {
          rejectPending = reject;
        }),
    );
    rerender(
      <Button variant="solid" onClick={failingAsyncClick}>
        Retryable action
      </Button>,
    );
    const retryBtn = screen.getByRole('button', { name: 'Retryable action' });
    fireEvent.click(retryBtn);
    fireEvent.click(retryBtn);
    expect(failingAsyncClick).toHaveBeenCalledTimes(1);
    rejectPending?.(new Error('network down'));
    await Promise.resolve();
    await Promise.resolve();
    fireEvent.click(retryBtn);
    expect(failingAsyncClick).toHaveBeenCalledTimes(2);
    rejectPending?.(new Error('second failure'));
    await Promise.resolve();

    const blockedClick = vi.fn();
    rerender(
      <Button
        variant="line"
        disabled
        disabledReason="Connect a model before running"
        onClick={blockedClick}
      >
        Start check
      </Button>,
    );
    const disabledBtn = screen.getByRole('button', { name: 'Start check' });
    expect(disabledBtn).not.toHaveAttribute('disabled');
    expect(disabledBtn).toHaveAttribute('aria-disabled', 'true');
    expect(disabledBtn).toHaveAttribute('title', 'Connect a model before running');
    const describedBy = disabledBtn.getAttribute('aria-describedby');
    expect(describedBy).toBeTruthy();
    expect(screen.getByText('Connect a model before running')).toHaveAttribute('id', describedBy ?? '');
    disabledBtn.focus();
    expect(document.activeElement).toBe(disabledBtn);
    fireEvent.click(disabledBtn);
    fireEvent.keyDown(disabledBtn, { key: 'Enter' });
    fireEvent.keyDown(disabledBtn, { key: ' ' });
    expect(blockedClick).not.toHaveBeenCalled();

    const plainDisabledClick = vi.fn();
    rerender(
      <Button variant="ghost" disabled disabledReason="   " onClick={plainDisabledClick}>
        Unavailable
      </Button>,
    );
    const plainDisabledBtn = screen.getByRole('button', { name: 'Unavailable' });
    expect(plainDisabledBtn).toBeDisabled();
    expect(plainDisabledBtn).toHaveAttribute('aria-disabled', 'true');
    expect(plainDisabledBtn).not.toHaveAttribute('aria-describedby');
    fireEvent.click(plainDisabledBtn);
    expect(plainDisabledClick).not.toHaveBeenCalled();
  });

  it('renders ListRow across normal, failed, and needs_you states with icon + status word and one trailing action', () => {
    const cases: ReadonlyArray<{
      state: ListRowState;
      title: string;
      meta: string;
      expectedStatus?: string;
    }> = [
      { state: 'normal', title: 'Compared 3 backup rules', meta: '14:05' },
      { state: 'failed', title: 'Could not open the project', meta: '13:40', expectedStatus: 'Failed' },
      { state: 'needs_you', title: 'Client email draft', meta: 'Waiting for answer', expectedStatus: 'Needs you' },
    ];

    for (const item of cases) {
      const onAction = vi.fn();
      const onRowClick = vi.fn();
      const { container, unmount } = render(
        <ListRow
          title={item.title}
          meta={item.meta}
          state={item.state}
          icon={<GlobeIcon size={18} />}
          onClick={onRowClick}
          action={
            <Button variant="line" size="sm" onClick={onAction}>
              Open
            </Button>
          }
          testId={`row-${item.state}`}
        />,
      );

      const row = screen.getByTestId(`row-${item.state}`);
      expect(row).toHaveAttribute('data-row-state', item.state);
      expect(screen.getByText(item.title)).toBeInTheDocument();
      expect(screen.getByText(item.meta)).toBeInTheDocument();
      if (item.expectedStatus) {
        const statusEl = screen.getByText(item.expectedStatus);
        expect(statusEl).toBeInTheDocument();
        expect(statusEl.closest('.ui-list-row-status')?.querySelector('svg')).not.toBeNull();
      }
      const rowTrigger = screen.getByRole('button', {
        name: (accessibleName) =>
          accessibleName.includes(item.title) &&
          accessibleName.includes(item.meta) &&
          (!item.expectedStatus || accessibleName.includes(item.expectedStatus)),
      });
      fireEvent.click(rowTrigger);
      expect(onRowClick).toHaveBeenCalledTimes(1);
      fireEvent.click(screen.getByRole('button', { name: 'Open' }));
      expect(onAction).toHaveBeenCalledTimes(1);
      expect(container.querySelectorAll('button button')).toHaveLength(0);
      unmount();
    }

    render(
      <ListRow
        title="Static summary row"
        meta="Updated just now"
        ariaLabel="Static summary group"
        testId="row-static"
      />,
    );
    const staticRow = screen.getByRole('group', { name: 'Static summary group' });
    expect(staticRow).toHaveAttribute('data-testid', 'row-static');
  });

  it('renders AttentionCard for question and permission kinds with plain-text-only untrusted content and a single solid primary button', () => {
    const untrustedMarkdownAndHtml =
      '**Urgent** [click here](https://example.invalid) <a href="https://evil.invalid">link</a> <img src="x" alt="bad" /> <script>window.x=1</script>';
    const onAllow = vi.fn();
    const onDeny = vi.fn();

    const { container, rerender } = render(
      <AttentionCard
        kind="permission"
        source="Aura"
        title="Can Aura restart the backup timer?"
        body={untrustedMarkdownAndHtml}
        details={['Target: nightly-backup.timer', untrustedMarkdownAndHtml]}
        helperText="Nothing is deleted."
        secondaryActions={[{ label: "Don't allow", variant: 'line', onClick: onDeny }]}
        primaryAction={{ label: 'Allow', onClick: onAllow }}
        testId="attention-card"
      />,
    );

    const region = screen.getByRole('region', { name: 'Can Aura restart the backup timer?' });
    expect(region).toHaveAttribute('data-attention-kind', 'permission');
    expect(screen.getByText('Permission needed')).toBeInTheDocument();
    expect(screen.getByText('Aura')).toBeInTheDocument();
    expect(screen.getByText('Nothing is deleted.')).toBeInTheDocument();

    expect(container.querySelectorAll('a')).toHaveLength(0);
    expect(container.querySelectorAll('img')).toHaveLength(0);
    expect(container.querySelectorAll('script')).toHaveLength(0);
    expect(container.querySelectorAll('strong')).toHaveLength(0);
    expect(screen.getAllByText(untrustedMarkdownAndHtml)).toHaveLength(2);
    expect(container.querySelectorAll('.ui-btn-solid')).toHaveLength(1);

    fireEvent.click(screen.getByRole('button', { name: 'Allow' }));
    fireEvent.click(screen.getByRole('button', { name: "Don't allow" }));
    expect(onAllow).toHaveBeenCalledTimes(1);
    expect(onDeny).toHaveBeenCalledTimes(1);

    rerender(
      <AttentionCard
        kind="question"
        source="Writer asks"
        title={untrustedMarkdownAndHtml}
        body="Choose a tone for the reply."
        secondaryActions={[
          { label: 'Keep it formal', variant: 'line' },
          { label: 'Friendly terms', variant: 'line' },
        ]}
        helperText="Or type your own answer below."
        testId="attention-card"
      />,
    );

    const questionRegion = screen.getByRole('region', { name: untrustedMarkdownAndHtml });
    expect(questionRegion).toHaveAttribute('data-attention-kind', 'question');
    expect(screen.getByText('Question')).toBeInTheDocument();
    expect(screen.getByText('Writer asks')).toBeInTheDocument();
    expect(container.querySelectorAll('a, img, script, strong')).toHaveLength(0);
    expect(container.querySelectorAll('.ui-btn-solid')).toHaveLength(0);
  });

  it('renders WorkCard across every group state, task state, check state, privacy chip, and single solid primary action', () => {
    const groupStates: ReadonlyArray<{ state: WorkCardState; expectedBadge: string }> = [
      { state: 'working', expectedBadge: 'Working' },
      { state: 'queued', expectedBadge: 'Starts in a moment' },
      { state: 'needs_you', expectedBadge: 'Needs you' },
      { state: 'checking', expectedBadge: 'Checking' },
      { state: 'changes_ready', expectedBadge: 'Changes ready' },
      { state: 'done', expectedBadge: 'Done' },
      { state: 'partial', expectedBadge: 'Partially ready' },
      { state: 'mixed', expectedBadge: 'Partially ready' },
      { state: 'paused_limit', expectedBadge: 'Paused at limit' },
      { state: 'failed', expectedBadge: 'Failed' },
      { state: 'cancelled', expectedBadge: 'Stopped' },
    ];

    const taskStates: readonly WorkTaskState[] = [
      'waiting',
      'starting',
      'running',
      'needs_you',
      'paused',
      'done',
      'failed',
      'cancelled',
      'skipped',
    ];

    for (const item of groupStates) {
      const onPrimary = vi.fn();
      const onSecondary = vi.fn();
      const onDetails = vi.fn();
      const { container, unmount } = render(
        <WorkCard
          title={`Work card ${item.state}`}
          state={item.state}
          summary={`Summary for ${item.state}`}
          progressLabel="2 of 4"
          costLabel="$0.42"
          isPrivate={item.state === 'done'}
          headerAction={{ label: 'Details', onClick: onDetails }}
          primaryAction={{ label: 'Continue', onClick: onPrimary }}
          secondaryActions={[{ label: 'Stop', variant: 'danger', onClick: onSecondary }]}
          testId={`work-card-${item.state}`}
        />,
      );

      const card = screen.getByRole('region', { name: `Work card ${item.state}` });
      expect(card).toHaveAttribute('data-work-state', item.state);
      expect(screen.getByText(item.expectedBadge)).toBeInTheDocument();
      expect(screen.getByText(`Summary for ${item.state}`)).toBeInTheDocument();
      expect(screen.getByText('2 of 4')).toBeInTheDocument();
      expect(screen.getByText('$0.42')).toBeInTheDocument();
      if (item.state === 'done') {
        expect(screen.getByText('Kept on this computer')).toBeInTheDocument();
      }
      expect(container.querySelectorAll('.ui-btn-solid')).toHaveLength(1);
      fireEvent.click(screen.getByRole('button', { name: 'Details' }));
      fireEvent.click(screen.getByRole('button', { name: 'Continue' }));
      fireEvent.click(screen.getByRole('button', { name: 'Stop' }));
      expect(onDetails).toHaveBeenCalledTimes(1);
      expect(onPrimary).toHaveBeenCalledTimes(1);
      expect(onSecondary).toHaveBeenCalledTimes(1);
      unmount();
    }

    const onSelectTask = vi.fn();
    const checkStatuses: ReadonlyArray<{ status: WorkCardCheckStatus; label: string }> = [
      { status: 'approved', label: 'Checked' },
      { status: 'changes_requested', label: 'Check found issues' },
      { status: 'unavailable', label: 'Not checked' },
    ];

    for (const checkItem of checkStatuses) {
      const { unmount } = render(
        <WorkCard
          title="All task rows"
          state="working"
          checkStatus={checkItem.status}
          checkSummary="Review notes"
          tasks={taskStates.map((taskState, index) => ({
            id: `task-${index}`,
            title: `Task ${taskState}`,
            state: taskState,
            personaName: index === 0 ? 'Custom helper' : undefined,
            detail: `Detail ${taskState}`,
            isPrivate: index === 1,
            onSelect: index === 0 ? onSelectTask : undefined,
          }))}
        />,
      );

      expect(screen.getByText(checkItem.label)).toBeInTheDocument();
      expect(screen.getByText('Review notes')).toBeInTheDocument();
      for (const taskState of taskStates) {
        expect(screen.getByText(`Task ${taskState}`)).toBeInTheDocument();
      }
      fireEvent.click(screen.getByRole('button', { name: /Task waiting/ }));
      expect(screen.getByText('Kept on this computer')).toBeInTheDocument();
      unmount();
    }
    expect(onSelectTask).toHaveBeenCalledTimes(checkStatuses.length);
  });

  it('renders ViewTabs with 2 to 4 tabs, roving tabIndex, and full keyboard arrow/Home/End navigation', () => {
    const onChange = vi.fn();
    const tabs = [
      { id: 'working', label: 'Working now', count: 2 },
      { id: 'personas', label: 'Personas' },
      { id: 'disabled_tab', label: 'Locked', disabled: true },
      { id: 'history', label: 'Finished' },
    ] as const;

    const { rerender } = render(
      <ViewTabs
        tabs={tabs}
        activeId="working"
        onChange={onChange}
        ariaLabel="Team views"
        panelIdPrefix="team-panel"
      />,
    );

    const tablist = screen.getByRole('tablist', { name: 'Team views' });
    expect(tablist).toBeInTheDocument();

    const tabWorking = screen.getByRole('tab', { name: /Working now/ });
    const tabPersonas = screen.getByRole('tab', { name: 'Personas' });
    const tabDisabled = screen.getByRole('tab', { name: 'Locked' });
    const tabHistory = screen.getByRole('tab', { name: 'Finished' });

    expect(tabWorking).toHaveAttribute('aria-selected', 'true');
    expect(tabWorking).toHaveAttribute('tabindex', '0');
    expect(tabWorking).toHaveAttribute('aria-controls', 'team-panel-working');
    expect(tabPersonas).toHaveAttribute('aria-selected', 'false');
    expect(tabPersonas).toHaveAttribute('tabindex', '-1');
    expect(tabDisabled).toBeDisabled();

    tabWorking.focus();
    fireEvent.keyDown(tabWorking, { key: 'ArrowRight' });
    expect(onChange).toHaveBeenLastCalledWith('personas');
    expect(document.activeElement).toBe(tabPersonas);

    rerender(
      <ViewTabs
        tabs={tabs}
        activeId="personas"
        onChange={onChange}
        ariaLabel="Team views"
        panelIdPrefix="team-panel"
      />,
    );

    fireEvent.keyDown(tabPersonas, { key: 'ArrowRight' });
    expect(onChange).toHaveBeenLastCalledWith('history');
    expect(document.activeElement).toBe(tabHistory);

    fireEvent.keyDown(tabHistory, { key: 'ArrowRight' });
    expect(onChange).toHaveBeenLastCalledWith('working');
    expect(document.activeElement).toBe(tabWorking);

    fireEvent.keyDown(tabWorking, { key: 'ArrowLeft' });
    expect(onChange).toHaveBeenLastCalledWith('history');
    expect(document.activeElement).toBe(tabHistory);

    fireEvent.keyDown(tabHistory, { key: 'Home' });
    expect(onChange).toHaveBeenLastCalledWith('working');
    expect(document.activeElement).toBe(tabWorking);

    fireEvent.keyDown(tabWorking, { key: 'End' });
    expect(onChange).toHaveBeenLastCalledWith('history');
    expect(document.activeElement).toBe(tabHistory);

    const onTwoTabChange = vi.fn();
    rerender(
      <ViewTabs
        tabs={[
          { id: 'working', label: 'Working now' },
          { id: 'personas', label: 'Personas' },
        ]}
        activeId="working"
        onChange={onTwoTabChange}
        ariaLabel="Compact views"
      />,
    );
    fireEvent.click(screen.getByRole('tab', { name: 'Personas' }));
    expect(onTwoTabChange).toHaveBeenCalledWith('personas');

    rerender(
      <ViewTabs
        tabs={[
          { id: 'disabled_first', label: 'Locked', disabled: true },
          { id: 'working', label: 'Working now' },
          { id: 'personas', label: 'Personas' },
        ]}
        activeId="missing_id"
        onChange={onTwoTabChange}
        ariaLabel="Fallback tablist"
      />,
    );
    expect(screen.getByRole('tab', { name: 'Locked' })).toHaveAttribute('tabindex', '-1');
    expect(screen.getByRole('tab', { name: 'Working now' })).toHaveAttribute('tabindex', '0');
    expect(screen.getByRole('tab', { name: 'Personas' })).toHaveAttribute('tabindex', '-1');
  });

  it('renders Skeleton without spinners and keeps EmptyState, LoadError failed, and LoadError offline visually and semantically distinct', () => {
    const onStartChat = vi.fn();
    const onRetryFailed = vi.fn();
    const onRetryOffline = vi.fn();

    const { container } = render(
      <div>
        <Skeleton rows={3} label="Loading work" testId="fb-loading" />
        <EmptyState
          title="Nobody is working right now"
          description="Give Aura a big job in any chat."
          action={{ label: 'Start a chat', onClick: onStartChat }}
          testId="fb-empty"
        />
        <LoadError
          variant="failed"
          title="Couldn't load the work"
          description="The work itself is not affected."
          onRetry={onRetryFailed}
          testId="fb-failed"
        />
        <LoadError
          variant="offline"
          title="Can't reach Aura"
          description="Work on your server continues."
          lastUpdated="14:20"
          onRetry={onRetryOffline}
          testId="fb-offline"
        />
      </div>,
    );

    const skeleton = screen.getByTestId('fb-loading');
    expect(skeleton).toHaveAttribute('role', 'status');
    expect(skeleton).toHaveAttribute('aria-busy', 'true');
    expect(skeleton).toHaveAttribute('aria-label', 'Loading work');
    expect(skeleton.querySelectorAll('.ui-skeleton-row')).toHaveLength(3);
    expect(skeleton.querySelectorAll('svg')).toHaveLength(0);

    const empty = screen.getByTestId('fb-empty');
    const failed = screen.getByTestId('fb-failed');
    const offline = screen.getByTestId('fb-offline');

    expect(empty).toHaveAttribute('data-feedback-kind', 'empty');
    expect(failed).toHaveAttribute('data-feedback-kind', 'failed');
    expect(offline).toHaveAttribute('data-feedback-kind', 'offline');

    expect(failed).toHaveAttribute('role', 'alert');
    expect(offline).toHaveAttribute('role', 'status');
    expect(empty).not.toHaveAttribute('role', 'alert');
    expect(empty).not.toHaveAttribute('role', 'status');

    expect(empty).toHaveClass('ui-feedback-empty');
    expect(failed).toHaveClass('ui-feedback-failed');
    expect(offline).toHaveClass('ui-feedback-offline');

    expect(screen.getByText('Problem loading')).toBeInTheDocument();
    expect(screen.getByText('Offline')).toBeInTheDocument();
    expect(screen.getByText('Last updated 14:20')).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: 'Start a chat' }));
    expect(onStartChat).toHaveBeenCalledTimes(1);

    const retryButtons = screen.getAllByRole('button', { name: 'Try again' });
    expect(retryButtons).toHaveLength(2);
    fireEvent.click(retryButtons[0]);
    fireEvent.click(retryButtons[1]);
    expect(onRetryFailed).toHaveBeenCalledTimes(1);
    expect(onRetryOffline).toHaveBeenCalledTimes(1);
    expect(container.querySelectorAll('.spinner, [data-spinner]')).toHaveLength(0);
  });
});

describe('Shared UI reduced-motion and motion-duration contract', () => {
  it('disables animations and transitions under prefers-reduced-motion and forbids spinning keyframes', async () => {
    const fsModName = 'node:fs';
    const fs = (await import(/* @vite-ignore */ fsModName)) as {
      readFileSync: (path: string, encoding: 'utf8') => string;
    };
    const uiCss = fs.readFileSync('src/styles/ui-foundation.css', 'utf8');
    const generatedCss = fs.readFileSync('src/styles/tokens.generated.css', 'utf8');

    expect(uiCss).not.toMatch(/@keyframes\s+.*spin/i);
    expect(uiCss).not.toMatch(/rotate\(/i);
    expect(uiCss).not.toMatch(/transition[^;]*\b\d+m?s\b/i);
    expect(uiCss).not.toMatch(/animation[^;]*\b\d+m?s\b/i);

    const reducedUiBlock = /@media\s*\(prefers-reduced-motion:\s*reduce\)\s*\{([\s\S]*?)\n\}/.exec(uiCss);
    expect(reducedUiBlock).not.toBeNull();
    const reducedUiContent = reducedUiBlock?.[1] ?? '';
    expect(reducedUiContent).toContain('animation: none;');
    expect(reducedUiContent).toContain('transition: none;');
    for (const selector of [
      '.ui-btn',
      '.ui-list-row',
      '.ui-attention-card',
      '.ui-work-card',
      '.ui-work-task',
      '.ui-tabs-trigger',
      '.ui-skeleton',
      '.ui-feedback-card',
    ]) {
      expect(reducedUiContent).toContain(selector);
    }

    const reducedTokensBlock = /@media\s*\(prefers-reduced-motion:\s*reduce\)\s*\{([\s\S]*?)\n\}/.exec(generatedCss);
    expect(reducedTokensBlock).not.toBeNull();
    const reducedTokensContent = reducedTokensBlock?.[1] ?? '';
    expect(reducedTokensContent).toContain('--motion-fast: 0ms;');
    expect(reducedTokensContent).toContain('--motion-normal: 0ms;');
    expect(reducedTokensContent).toContain('--motion-max: 0ms;');
  });
});
