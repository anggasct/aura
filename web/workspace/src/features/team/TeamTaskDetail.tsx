import { useCallback, useEffect, useRef, useState } from 'react';
import type { AuraWorkspaceClient } from '../../api/client';
import type {
  ApprovalCard,
  ApprovalResolveAction,
  TeamGroup,
  TeamTask,
  TeamTaskDetailResponse,
} from '../../api/types';
import {
  AlertTriangleIcon,
  CheckCircleIcon,
  ChevronDownIcon,
  CopyIcon,
  LockIcon,
  MessageSquareIcon,
  SendIcon,
  StopCircleIcon,
} from '../../components/Icons';
import { AttentionCard, Button, LoadError, Skeleton } from '../../components/ui';
import { TeamApprovalBlock, TeamQuestionBlock, TeamWorktreeActions } from './WorkCard';
import {
  answerTeamQuestion,
  discardTeamChanges,
  extendTeamGroup,
  finishTeamGroup,
  mergeTeamChanges,
  messageTeamTask,
  resolveTeamApproval,
  retryTeamGroup,
  stopTeamTask,
} from './teamActions';
import {
  describeTeamGroup,
  formatMicrosUsd,
  formatTeamActionError,
  formatTeamCheckStatus,
  formatTeamClockTime,
  formatTeamDuration,
  formatTeamErrorMessage,
  formatTeamFocusTool,
  isActiveTeamGroup,
  isSettledTeamGroup,
  isSyntheticChildGroup,
  visibleTaskPersonaName,
  type FormattedTeamActionError,
} from './teamUtils';

type MergeStrategy = 'squash' | 'merge' | 'ff' | 'cherry-pick';

export interface TeamTaskDetailProps {
  groupId: string;
  position: number;
  groups: readonly TeamGroup[];
  client: AuraWorkspaceClient;
  deviceId?: string;
  approvals?: readonly ApprovalCard[];
  disconnected?: boolean;
  lastUpdatedAt?: string | null;
  ownerTimezone?: string | null;
  onBack: () => void;
  onOpenChat: (sessionId: string) => void;
  onInspectWorktreeDiff?: (branch: string, sessionId?: string) => void;
  onResolveApproval?: (card: ApprovalCard, action: ApprovalResolveAction) => Promise<void>;
  onGroupMutated?: () => Promise<void> | void;
}

export function TeamTaskDetail({
  groupId,
  position,
  groups,
  client,
  deviceId,
  approvals = [],
  disconnected = false,
  lastUpdatedAt,
  ownerTimezone,
  onBack,
  onOpenChat,
  onInspectWorktreeDiff,
  onResolveApproval,
  onGroupMutated,
}: TeamTaskDetailProps) {
  const cachedGroup = groups.find((g) => g.id === groupId) || null;
  const cachedGroupRef = useRef<TeamGroup | null>(cachedGroup);
  cachedGroupRef.current = cachedGroup;
  const cachedTaskChildId =
    cachedGroup?.tasks?.find((t) => t.position === position)?.child_id ||
    cachedGroup?.tasks?.[0]?.child_id ||
    '';

  const [fetchedGroup, setFetchedGroup] = useState<TeamGroup | null>(cachedGroup);
  const [detail, setDetail] = useState<TeamTaskDetailResponse | null>(null);
  const [loading, setLoading] = useState(!cachedGroup);
  const [loadError, setLoadError] = useState<FormattedTeamActionError | null>(null);
  const [detailError, setDetailError] = useState<FormattedTeamActionError | null>(null);
  const [busyKey, setBusyKey] = useState<string | null>(null);
  const [actionError, setActionError] = useState<FormattedTeamActionError | null>(null);
  const [actionNotice, setActionNotice] = useState<string | null>(null);
  const [followUpText, setFollowUpText] = useState('');
  const [sendMenuOpen, setSendMenuOpen] = useState(false);
  const [interruptMode, setInterruptMode] = useState(false);
  const [questionAnswer, setQuestionAnswer] = useState('');
  const [mergeStrategy, setMergeStrategy] = useState<MergeStrategy>('squash');
  const [copiedDiag, setCopiedDiag] = useState(false);

  const busyRef = useRef(false);
  const loadSeqRef = useRef(0);
  const sendMenuRef = useRef<HTMLDivElement | null>(null);
  const sendMenuBtnRef = useRef<HTMLButtonElement | null>(null);
  const copyTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  useEffect(() => {
    return () => {
      if (copyTimerRef.current) clearTimeout(copyTimerRef.current);
    };
  }, []);

  useEffect(() => {
    setFetchedGroup(cachedGroupRef.current);
    setDetail(null);
    setLoadError(null);
    setDetailError(null);
    setActionError(null);
    setActionNotice(null);
    setSendMenuOpen(false);
    setInterruptMode(false);
    setLoading(!cachedGroupRef.current);
  }, [groupId, position]);

  useEffect(() => {
    if (!sendMenuOpen) return;
    const onMouseDown = (event: MouseEvent) => {
      if (sendMenuRef.current && !sendMenuRef.current.contains(event.target as Node)) {
        setSendMenuOpen(false);
      }
    };
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        setSendMenuOpen(false);
        sendMenuBtnRef.current?.focus();
      }
    };
    document.addEventListener('mousedown', onMouseDown);
    document.addEventListener('keydown', onKeyDown);
    return () => {
      document.removeEventListener('mousedown', onMouseDown);
      document.removeEventListener('keydown', onKeyDown);
    };
  }, [sendMenuOpen]);

  const group = cachedGroup || fetchedGroup;
  const matchedTask: TeamTask | null =
    group?.tasks?.find((t) => t.position === position) ||
    group?.tasks?.[0] ||
    detail?.task ||
    null;

  const loadData = useCallback(async () => {
    const seq = ++loadSeqRef.current;
    setLoadError(null);
    setDetailError(null);
    const currentCached = cachedGroupRef.current;
    if (!currentCached) {
      setLoading(true);
    }
    let resolvedGroup = currentCached;
    if (!resolvedGroup) {
      try {
        resolvedGroup = await client.getTeamGroup(groupId);
        if (seq !== loadSeqRef.current) return;
        setFetchedGroup(resolvedGroup);
      } catch (err) {
        if (seq !== loadSeqRef.current) return;
        setLoadError(formatTeamActionError(err));
        setLoading(false);
        return;
      }
    }
    const targetTask =
      resolvedGroup.tasks?.find((t) => t.position === position) || resolvedGroup.tasks?.[0];
    if (!targetTask?.child_id) {
      if (seq !== loadSeqRef.current) return;
      setDetail(null);
      setLoading(false);
      return;
    }
    try {
      const taskDetail = await client.getTeamTaskDetail(targetTask.child_id, 200);
      if (seq !== loadSeqRef.current) return;
      setDetail(taskDetail);
    } catch (err) {
      if (seq !== loadSeqRef.current) return;
      setDetailError(formatTeamActionError(err));
    } finally {
      if (seq === loadSeqRef.current) {
        setLoading(false);
      }
    }
  }, [client, groupId, position]);

  useEffect(() => {
    void loadData();
  }, [loadData, cachedGroup?.updated_at, cachedTaskChildId]);

  const isAnyBusy = busyKey !== null;

  const runAction = async (key: string, fn: () => Promise<void>, successText?: string) => {
    if (busyRef.current) return;
    busyRef.current = true;
    setBusyKey(key);
    setActionError(null);
    setActionNotice(null);
    try {
      await fn();
      if (successText) setActionNotice(successText);
      await onGroupMutated?.();
      await loadData();
    } catch (err) {
      setActionError(formatTeamActionError(err));
    } finally {
      busyRef.current = false;
      setBusyKey(null);
    }
  };

  const handleStop = () =>
    group && matchedTask
      ? runAction('stop', () => stopTeamTask(client, group, matchedTask), 'Stopped.')
      : Promise.resolve();

  const handleRetryTask = () =>
    group && matchedTask
      ? runAction(
          'retry',
          () =>
            retryTeamGroup(
              client,
              group,
              (group.state || '').toLowerCase() === 'cancelled' ? undefined : [matchedTask.position],
            ),
          'Started again.',
        )
      : Promise.resolve();

  const handleExtendLimit = () =>
    group ? runAction('extend', () => extendTeamGroup(client, group), 'Allowed $1 more.') : Promise.resolve();

  const handleFinishGroup = () =>
    group ? runAction('finish', () => finishTeamGroup(client, group), 'Finishing now.') : Promise.resolve();

  const handleSendFollowUp = async (interrupt: boolean) => {
    if (!group || !matchedTask?.child_id) return;
    const message = followUpText.trim();
    if (!message) return;
    setSendMenuOpen(false);
    await runAction(
      'message',
      async () => {
        await messageTeamTask(client, group, matchedTask.child_id, message, interrupt);
        setFollowUpText('');
        setInterruptMode(false);
      },
      interrupt ? 'Interrupted with your note.' : 'Sent your note.',
    );
  };

  const handleAnswerQuestion = async () => {
    if (!matchedTask?.question) return;
    const answer = questionAnswer.trim();
    if (!answer) {
      setActionError({ userMessage: 'Write an answer first.', rawDetail: '' });
      return;
    }
    const tokenId = matchedTask.question.token_id;
    await runAction(
      'answer',
      async () => {
        await answerTeamQuestion(client, tokenId, answer);
        setQuestionAnswer('');
      },
      'Answer sent.',
    );
  };

  const handleResolveTaskApproval = (action: ApprovalResolveAction) =>
    matchedTask?.approval
      ? runAction(`approval:${action}`, () =>
          resolveTeamApproval(client, matchedTask.approval!.token_id, action, approvals, onResolveApproval),
        )
      : Promise.resolve();

  const handleMerge = () =>
    group && matchedTask?.child_id
      ? runAction(
          'merge',
          () => mergeTeamChanges(client, group, matchedTask.child_id, mergeStrategy, deviceId),
          'Changes applied to your project.',
        )
      : Promise.resolve();

  const handleDiscard = () =>
    group && matchedTask?.child_id
      ? runAction(
          'discard',
          () => discardTeamChanges(client, group, matchedTask.child_id, deviceId),
          'Changes thrown away.',
        )
      : Promise.resolve();

  const handleCopyDiagnostics = async () => {
    if (!group || !matchedTask) return;
    const payload = JSON.stringify(
      {
        group_id: group.id,
        round: group.round,
        group_state: group.state,
        position: matchedTask.position,
        attempt: matchedTask.attempt,
        child_id: matchedTask.child_id,
        task_state: matchedTask.state,
        error: matchedTask.error,
        changes: matchedTask.changes,
        check: group.check,
      },
      null,
      2,
    );
    try {
      await navigator.clipboard?.writeText(payload);
      setCopiedDiag(true);
      if (copyTimerRef.current) clearTimeout(copyTimerRef.current);
      copyTimerRef.current = setTimeout(() => setCopiedDiag(false), 1600);
    } catch {
      setActionError({ userMessage: 'Could not copy diagnostics.', rawDetail: '' });
    }
  };

  if (!group || !matchedTask) {
    return (
      <section className="team-page" data-testid="team-task-detail">
        <div className="team-detail-back">
          <Button variant="ghost" size="sm" testId="team-detail-back-btn" onClick={onBack}>
            ← Team
          </Button>
        </div>
        {loading ? (
          <Skeleton rows={3} label="Loading" />
        ) : (
          <LoadError
            variant="failed"
            title="Couldn't load the work"
            description={
              loadError
                ? 'The work itself is not affected. This is only the list.'
                : 'This item is no longer available.'
            }
            retryLabel="Try again"
            onRetry={loadData}
          />
        )}
      </section>
    );
  }

  const settled = isSettledTeamGroup(group);
  const active = isActiveTeamGroup(group);
  const taskActive =
    matchedTask.state === 'running' ||
    matchedTask.state === 'starting' ||
    matchedTask.state === 'waiting';
  const personaName = visibleTaskPersonaName(matchedTask);
  const targetLabel = personaName || 'this worker';
  const elapsed = formatTeamDuration(
    matchedTask.started_at || group.created_at,
    matchedTask.completed_at || group.completed_at,
  );
  const costText =
    group.cost_known && matchedTask.cost_micros > 0 ? formatMicrosUsd(matchedTask.cost_micros) : '';
  const metaParts = [
    personaName,
    group.session_title ? `for ${group.session_title}` : '',
    elapsed,
    costText ? `about ${costText}` : '',
  ].filter(Boolean);

  const checkStatus = formatTeamCheckStatus(group.check, settled);
  const errInfo = matchedTask.error ? formatTeamErrorMessage(matchedTask.error) : null;
  const outputText = detail?.output || matchedTask.preview || '';
  const canMessage =
    Boolean(matchedTask.child_id) &&
    matchedTask.state !== 'skipped' &&
    (group.state || '').toLowerCase() !== 'paused_limit';
  const canRetry =
    !isSyntheticChildGroup(group.id) &&
    (matchedTask.state === 'failed' ||
      matchedTask.state === 'cancelled' ||
      matchedTask.state === 'skipped' ||
      (group.state || '').toLowerCase() === 'cancelled');
  const presentation = describeTeamGroup(group);
  const doneCount = group.counts?.done ?? group.tasks.filter((t) => t.state === 'done').length;
  const stopLabel = !matchedTask.child_id && group.tasks.length > 1 ? 'Stop job' : 'Stop';

  return (
    <section className="team-page" data-testid="team-task-detail">
      <div className="team-detail-back">
        <Button variant="ghost" size="sm" testId="team-detail-back-btn" onClick={onBack}>
          ← Team
        </Button>
      </div>

      {disconnected ? (
        <LoadError
          variant="offline"
          title="Can't reach Aura"
          description="Work on your Aura server continues."
          lastUpdated={formatTeamClockTime(lastUpdatedAt || group.updated_at, ownerTimezone) || undefined}
          retryLabel="Try again"
          onRetry={loadData}
        />
      ) : null}

      <header className="team-detail-header">
        <div className="team-detail-heading">
          <h1 className="team-page-title">{matchedTask.title || group.title}</h1>
          {metaParts.length > 0 ? (
            <p className="team-detail-meta">{metaParts.join(', ')}</p>
          ) : null}
        </div>
        <div className="team-detail-actions">
          {group.session_id ? (
            <Button
              variant="line"
              size="sm"
              testId="team-detail-open-chat"
              onClick={() => onOpenChat(group.session_id)}
            >
              Open chat
            </Button>
          ) : null}
          {active || taskActive ? (
            <Button
              variant="line"
              size="sm"
              icon={<StopCircleIcon size={15} />}
              busy={busyKey === 'stop'}
              disabled={isAnyBusy && busyKey !== 'stop'}
              testId="team-detail-stop"
              onClick={handleStop}
            >
              {stopLabel}
            </Button>
          ) : null}
        </div>
      </header>

      {(group.state || '').toLowerCase() === 'paused_limit' ? (
        <AttentionCard
          kind="permission"
          badgeLabel="Limit reached"
          title={presentation.headline}
          body={presentation.summary}
          primaryAction={{
            label: 'Allow $1 more',
            busy: busyKey === 'extend',
            disabled: isAnyBusy && busyKey !== 'extend',
            testId: 'team-detail-extend',
            onClick: handleExtendLimit,
          }}
          secondaryActions={[
            {
              label: doneCount > 0 ? `Finish with these ${doneCount}` : 'Finish now',
              variant: 'line',
              busy: busyKey === 'finish',
              disabled: isAnyBusy && busyKey !== 'finish',
              testId: 'team-detail-finish',
              onClick: handleFinishGroup,
            },
          ]}
        />
      ) : null}

      {matchedTask.question ? (
        <TeamQuestionBlock
          tokenId={matchedTask.question.token_id}
          questionText={matchedTask.question.text}
          sourceName={personaName || matchedTask.title}
          inputLabel="Write your answer"
          value={questionAnswer}
          busy={busyKey === 'answer'}
          disabled={isAnyBusy && busyKey !== 'answer'}
          wrapTestId={`team-detail-question-${matchedTask.question.token_id}`}
          submitTestId="team-detail-answer-submit"
          onChange={setQuestionAnswer}
          onSubmit={() => void handleAnswerQuestion()}
        />
      ) : null}

      {matchedTask.approval ? (
        <TeamApprovalBlock
          title={
            approvals.find((a) => a.token_id === matchedTask.approval?.token_id)?.ask?.title ||
            matchedTask.approval.summary
          }
          body={approvals.find((a) => a.token_id === matchedTask.approval?.token_id)?.ask?.detail}
          sourceName={personaName || matchedTask.title}
          allowBusy={busyKey === 'approval:approve'}
          denyBusy={busyKey === 'approval:reject'}
          disabled={isAnyBusy && !busyKey?.startsWith('approval:')}
          allowTestId="team-detail-approve"
          denyTestId="team-detail-deny"
          onAllow={() => void handleResolveTaskApproval('approve')}
          onDeny={() => void handleResolveTaskApproval('reject')}
        />
      ) : null}

      {checkStatus ? (
        <div
          className={`ui-work-check ${
            checkStatus === 'approved'
              ? 'ui-work-check-approved'
              : checkStatus === 'changes_requested'
                ? 'ui-work-check-changes'
                : 'ui-work-check-unavailable'
          }`}
          data-testid="team-detail-check-banner"
        >
          {checkStatus === 'approved' ? <CheckCircleIcon size={16} /> : <AlertTriangleIcon size={16} />}
          <div className="ui-work-check-body">
            <span className="ui-work-check-label">
              {checkStatus === 'approved'
                ? 'Checked'
                : checkStatus === 'changes_requested'
                  ? 'Check found issues'
                  : 'Not checked'}
            </span>
            {group.check?.summary ? (
              <span className="ui-work-check-summary">{group.check.summary}</span>
            ) : null}
          </div>
        </div>
      ) : null}

      {matchedTask.changes?.state === 'ready' && matchedTask.child_id ? (
        <div className="team-detail-card" data-testid="team-detail-worktree-card">
          <TeamWorktreeActions
            files={matchedTask.changes.files}
            branch={matchedTask.changes.branch}
            size="md"
            mergeBusy={busyKey === 'merge'}
            discardBusy={busyKey === 'discard'}
            disabled={isAnyBusy && busyKey !== 'merge' && busyKey !== 'discard'}
            testId="team-detail-worktree-actions"
            mergeTestId="team-detail-merge"
            diffTestId="team-detail-diff"
            discardTestId="team-detail-discard"
            onMerge={() => void handleMerge()}
            onDiff={onInspectWorktreeDiff ? (branch) => onInspectWorktreeDiff(branch, group.session_id) : undefined}
            onDiscard={() => void handleDiscard()}
          />
        </div>
      ) : null}

      {detailError ? (
        <div className="team-reload-banner" role="alert" data-testid="team-detail-load-error">
          <span>Couldn't load the full details.</span>
          <Button variant="line" size="sm" onClick={loadData}>
            Try again
          </Button>
        </div>
      ) : null}

      <section className="team-detail-section">
        <h2 className="team-section-heading">
          {settled || matchedTask.state === 'done' ? 'What it did' : 'What it is doing'}
        </h2>
        {detail && detail.events.length > 0 ? (
          <ul className="team-event-list">
            {detail.events.map((ev) => (
              <li key={ev.sequence} className="team-event-row">
                <span className="team-event-marker" aria-hidden="true" />
                <div className="team-event-body">
                  <span className="team-event-summary">
                    {ev.summary || (ev.tool_name ? formatTeamFocusTool(ev.tool_name) : 'Working')}
                  </span>
                  {ev.tool_name ? (
                    <span className="team-event-meta">{formatTeamFocusTool(ev.tool_name)}</span>
                  ) : null}
                </div>
              </li>
            ))}
          </ul>
        ) : (
          <p className="team-detail-copy">
            {matchedTask.state === 'waiting'
              ? 'Starts in a moment'
              : matchedTask.state === 'running'
                ? formatTeamFocusTool(matchedTask.focus_tool)
                : matchedTask.state === 'done'
                  ? 'Finished.'
                  : errInfo?.text || 'No steps recorded yet.'}
          </p>
        )}
      </section>

      {outputText || errInfo || matchedTask.private || checkStatus === 'unavailable' ? (
        <section className="team-detail-section" data-testid="team-detail-result">
          <div className="team-section-head-row">
            <h2 className="team-section-heading">Result</h2>
            <div className="team-section-chips">
              {matchedTask.private ? (
                <span className="ui-work-chip">
                  <LockIcon size={12} />
                  <span>Kept on this computer</span>
                </span>
              ) : null}
              {checkStatus === 'unavailable' ? (
                <span className="ui-work-chip">Not checked</span>
              ) : null}
            </div>
          </div>
          {errInfo && errInfo.text ? (
            <p className="team-detail-error">{errInfo.text}</p>
          ) : null}
          {outputText ? (
            <div className="team-detail-output">{outputText}</div>
          ) : null}
          {canRetry ? (
            <div className="ui-card-actions">
              <Button
                variant="solid"
                size="md"
                busy={busyKey === 'retry'}
                disabled={isAnyBusy && busyKey !== 'retry'}
                testId="team-detail-retry"
                onClick={handleRetryTask}
              >
                {(group.state || '').toLowerCase() === 'cancelled' ? 'Continue' : 'Try again'}
              </Button>
            </div>
          ) : null}
        </section>
      ) : null}

      {canMessage ? (
        <section className="team-detail-section">
          <form
            className="team-followup-form"
            onSubmit={(e) => {
              e.preventDefault();
              if (isAnyBusy) return;
              void handleSendFollowUp(interruptMode);
            }}
          >
            <div className="team-followup-input-wrap">
              <MessageSquareIcon size={16} />
              <input
                type="text"
                className="team-text-input"
                aria-label={`Tell ${targetLabel} something`}
                placeholder={`Tell ${targetLabel} something`}
                disabled={isAnyBusy}
                value={followUpText}
                onChange={(e) => setFollowUpText(e.target.value)}
              />
            </div>
            <div className="team-send-group">
              <Button
                type="submit"
                variant="solid"
                size="md"
                icon={<SendIcon size={14} />}
                busy={busyKey === 'message'}
                disabled={!followUpText.trim() || (isAnyBusy && busyKey !== 'message')}
                testId="team-followup-send"
              >
                {interruptMode ? 'Interrupt' : 'Send'}
              </Button>
              <div className="team-send-menu-wrap" ref={sendMenuRef}>
                <button
                  ref={sendMenuBtnRef}
                  type="button"
                  className="ui-btn ui-btn-line ui-btn-md"
                  aria-label="Send options"
                  aria-haspopup="menu"
                  aria-expanded={sendMenuOpen}
                  disabled={isAnyBusy}
                  data-testid="team-followup-menu-btn"
                  onClick={() => setSendMenuOpen((v) => !v)}
                >
                  <ChevronDownIcon size={14} />
                </button>
                {sendMenuOpen ? (
                  <div className="team-send-menu" role="menu" data-testid="team-followup-menu">
                    <button
                      type="button"
                      role="menuitemradio"
                      aria-checked={!interruptMode}
                      className="team-send-menu-item"
                      onClick={() => {
                        setInterruptMode(false);
                        setSendMenuOpen(false);
                      }}
                    >
                      <span>Send next</span>
                    </button>
                    <button
                      type="button"
                      role="menuitemradio"
                      aria-checked={interruptMode}
                      className="team-send-menu-item"
                      data-testid="team-followup-interrupt-option"
                      onClick={() => {
                        setInterruptMode(true);
                        setSendMenuOpen(false);
                        if (followUpText.trim()) {
                          void handleSendFollowUp(true);
                        }
                      }}
                    >
                      <span>Interrupt now</span>
                    </button>
                  </div>
                ) : null}
              </div>
            </div>
          </form>
        </section>
      ) : null}

      {detail?.asked ? (
        <section className="team-detail-section">
          <h2 className="team-section-heading">What Aura asked for</h2>
          <p className="team-detail-copy">{detail.asked}</p>
        </section>
      ) : null}

      {actionNotice ? (
        <div className="team-action-notice" role="status">
          {actionNotice}
        </div>
      ) : null}

      {actionError ? (
        <div className="team-action-error" role="alert">
          {actionError.userMessage}
        </div>
      ) : null}

      <details className="team-tech-details" data-testid="team-technical-details">
        <summary className="team-tech-summary">Technical details</summary>
        <div className="team-tech-body">
          <div className="team-tech-grid">
            <span>Group ID</span>
            <span className="team-mono">{group.id}</span>
            <span>Round</span>
            <span className="team-mono">{group.round}</span>
            <span>Position</span>
            <span className="team-mono">{matchedTask.position} (attempt {matchedTask.attempt})</span>
            {matchedTask.child_id ? (
              <>
                <span>Task ID</span>
                <span className="team-mono">{matchedTask.child_id}</span>
              </>
            ) : null}
            {matchedTask.changes?.branch ? (
              <>
                <span>Branch</span>
                <span className="team-mono">{matchedTask.changes.branch}</span>
              </>
            ) : null}
            {matchedTask.error ? (
              <>
                <span>Error code</span>
                <span className="team-mono">{matchedTask.error.code || 'unknown'}</span>
                <span>Error detail</span>
                <span>{matchedTask.error.message || 'none'}</span>
              </>
            ) : null}
            {actionError?.rawDetail ? (
              <>
                <span>Last action error</span>
                <span>{actionError.rawDetail}</span>
              </>
            ) : null}
            {detailError?.rawDetail ? (
              <>
                <span>Detail load error</span>
                <span>{detailError.rawDetail}</span>
              </>
            ) : null}
          </div>

          {matchedTask.changes?.state === 'ready' ? (
            <div className="team-strategy-row">
              <label htmlFor="team-merge-strategy" className="team-strategy-label">
                Merge strategy
              </label>
              <select
                id="team-merge-strategy"
                className="team-select"
                value={mergeStrategy}
                onChange={(e) => setMergeStrategy(e.target.value as MergeStrategy)}
              >
                <option value="squash">Squash</option>
                <option value="merge">Merge commit</option>
                <option value="ff">Fast-forward</option>
                <option value="cherry-pick">Cherry-pick</option>
              </select>
            </div>
          ) : null}

          {group.check?.findings && group.check.findings.length > 0 ? (
            <div className="team-tech-findings">
              {group.check.findings.map((f, idx) => (
                <div key={idx} className="team-tech-finding">
                  <span className="team-mono">[{f.severity}]</span> {f.location ? `${f.location}: ` : ''}
                  {f.issue}
                  {f.suggestion ? ` — ${f.suggestion}` : ''}
                </div>
              ))}
            </div>
          ) : null}

          <div className="ui-card-actions">
            <Button
              variant="line"
              size="sm"
              icon={<CopyIcon size={13} />}
              onClick={handleCopyDiagnostics}
            >
              {copiedDiag ? 'Copied' : 'Copy diagnostics'}
            </Button>
          </div>
        </div>
      </details>
    </section>
  );
}
