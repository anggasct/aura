import { useEffect, useRef, useState } from 'react';
import type { AuraWorkspaceClient } from '../../api/client';
import type { ApprovalCard, ApprovalResolveAction, TeamGroup, TeamTask } from '../../api/types';
import { GitBranchIcon, LockIcon } from '../../components/Icons';
import {
  AttentionCard,
  Button,
  WorkCard as FoundationWorkCard,
  type WorkCardAction,
  type WorkCardSecondaryAction,
  type WorkCardTask,
} from '../../components/ui';
import {
  answerTeamQuestion,
  discardTeamChanges,
  extendTeamGroup,
  finishTeamGroup,
  mergeTeamChanges,
  resolveTeamApproval,
  retryTeamGroup,
  stopTeamGroup,
} from './teamActions';
import {
  describeTeamGroup,
  formatMicrosUsd,
  formatTeamActionError,
  formatTeamCheckStatus,
  formatTeamDuration,
  formatTeamErrorMessage,
  formatTeamFocusTool,
  isSettledTeamGroup,
  isSyntheticChildGroup,
  mapTeamTaskState,
  visibleTaskPersonaName,
  type FormattedTeamActionError,
} from './teamUtils';

export interface TeamWorkCardProps {
  group: TeamGroup;
  client: AuraWorkspaceClient;
  deviceId?: string;
  approvals?: readonly ApprovalCard[];
  showSessionName?: boolean;
  highlighted?: boolean;
  onOpenTask?: (groupId: string, position: number) => void;
  onOpenChat?: (sessionId: string) => void;
  onInspectWorktreeDiff?: (branch: string, sessionId?: string) => void;
  onResolveApproval?: (card: ApprovalCard, action: ApprovalResolveAction) => Promise<void>;
  onGroupMutated?: () => Promise<void> | void;
}

export interface TeamQuestionBlockProps {
  tokenId: string;
  questionText: string;
  sourceName: string;
  inputLabel: string;
  value: string;
  busy: boolean;
  disabled?: boolean;
  submitTestId: string;
  wrapTestId: string;
  onChange: (value: string) => void;
  onSubmit: () => void;
}

export function TeamQuestionBlock({
  questionText,
  sourceName,
  inputLabel,
  value,
  busy,
  disabled = false,
  submitTestId,
  wrapTestId,
  onChange,
  onSubmit,
}: TeamQuestionBlockProps) {
  const locked = busy || disabled;
  return (
    <div className="team-inline-question" data-testid={wrapTestId}>
      <AttentionCard kind="question" title={questionText} source={sourceName} />
      <form
        className="team-inline-answer-form"
        onSubmit={(e) => {
          e.preventDefault();
          if (locked) return;
          onSubmit();
        }}
      >
        <input
          type="text"
          className="team-text-input"
          aria-label={inputLabel}
          placeholder="Write your answer..."
          disabled={locked}
          value={value}
          onChange={(e) => onChange(e.target.value)}
        />
        <Button type="submit" variant="solid" size="md" busy={busy} disabled={disabled} testId={submitTestId}>
          Answer
        </Button>
      </form>
    </div>
  );
}

export interface TeamApprovalBlockProps {
  title: string;
  body?: string;
  sourceName: string;
  allowBusy: boolean;
  denyBusy: boolean;
  disabled?: boolean;
  testId?: string;
  allowTestId: string;
  denyTestId: string;
  onAllow: () => void;
  onDeny: () => void;
}

export function TeamApprovalBlock({
  title,
  body,
  sourceName,
  allowBusy,
  denyBusy,
  disabled = false,
  testId,
  allowTestId,
  denyTestId,
  onAllow,
  onDeny,
}: TeamApprovalBlockProps) {
  return (
    <AttentionCard
      kind="permission"
      title={title}
      body={body}
      source={sourceName}
      testId={testId}
      primaryAction={{
        label: 'Allow',
        busy: allowBusy,
        disabled: disabled || denyBusy,
        testId: allowTestId,
        onClick: onAllow,
      }}
      secondaryActions={[
        {
          label: "Don't allow",
          variant: 'line',
          busy: denyBusy,
          disabled: disabled || allowBusy,
          testId: denyTestId,
          onClick: onDeny,
        },
      ]}
    />
  );
}

export interface TeamWorktreeActionsProps {
  files: number;
  branch: string;
  mergeBusy: boolean;
  discardBusy: boolean;
  disabled?: boolean;
  size?: 'sm' | 'md';
  testId: string;
  mergeTestId: string;
  diffTestId: string;
  discardTestId: string;
  onMerge: () => void;
  onDiff?: (branch: string) => void;
  onDiscard: () => void;
}

export function TeamWorktreeActions({
  files,
  branch,
  mergeBusy,
  discardBusy,
  disabled = false,
  size = 'sm',
  testId,
  mergeTestId,
  diffTestId,
  discardTestId,
  onMerge,
  onDiff,
  onDiscard,
}: TeamWorktreeActionsProps) {
  return (
    <div className="team-worktree-bar" data-testid={testId}>
      <div className="team-worktree-copy">
        <span className="team-worktree-title">
          <GitBranchIcon size={15} />
          <span>
            {files > 0
              ? `${files} ${files === 1 ? 'file' : 'files'} changed, in a separate copy`
              : 'Changes ready in a separate copy'}
          </span>
        </span>
        <span className="team-worktree-sub">
          Your project still has the old version until you use these changes.
        </span>
      </div>
      <div className="ui-card-actions">
        <Button
          variant="solid"
          size={size}
          busy={mergeBusy}
          disabled={disabled || discardBusy}
          testId={mergeTestId}
          onClick={onMerge}
        >
          Use these changes
        </Button>
        {onDiff && branch ? (
          <Button variant="line" size={size} disabled={disabled} testId={diffTestId} onClick={() => onDiff(branch)}>
            See them first
          </Button>
        ) : null}
        <Button
          variant="danger"
          size={size}
          busy={discardBusy}
          disabled={disabled || mergeBusy}
          testId={discardTestId}
          onClick={onDiscard}
        >
          Throw away
        </Button>
      </div>
    </div>
  );
}

export function WorkCard({
  group,
  client,
  deviceId,
  approvals = [],
  showSessionName = false,
  highlighted = false,
  onOpenTask,
  onOpenChat,
  onInspectWorktreeDiff,
  onResolveApproval,
  onGroupMutated,
}: TeamWorkCardProps) {
  const wrapRef = useRef<HTMLDivElement | null>(null);
  const busyRef = useRef(false);
  const [busyKey, setBusyKey] = useState<string | null>(null);

  useEffect(() => {
    if (highlighted) {
      wrapRef.current?.scrollIntoView?.({ block: 'nearest' });
    }
  }, [highlighted]);
  const [actionError, setActionError] = useState<FormattedTeamActionError | null>(null);
  const [answersByToken, setAnswersByToken] = useState<Record<string, string>>({});
  const [inlinePrivateOutput, setInlinePrivateOutput] = useState<{
    title: string;
    output: string;
  } | null>(null);

  const settled = isSettledTeamGroup(group);
  const isSynthetic = isSyntheticChildGroup(group.id);
  const presentation = describeTeamGroup(group);
  const tasks = group.tasks || [];
  const firstPosition = tasks[0]?.position ?? 1;
  const privateTasks = tasks.filter((t) => t.private);
  const readablePrivateTasks = privateTasks.filter(
    (t) => Boolean(t.preview) || t.state === 'done' || t.state === 'failed' || t.state === 'cancelled',
  );
  const allPrivate = tasks.length > 0 && privateTasks.length === tasks.length;
  const readyWorktreeTasks = tasks.filter((t) => t.changes?.state === 'ready' && Boolean(t.child_id));
  const checkStatus = formatTeamCheckStatus(group.check, settled);
  const isAnyBusy = busyKey !== null;

  const runAction = async (key: string, fn: () => Promise<void>) => {
    if (busyRef.current) return;
    busyRef.current = true;
    setBusyKey(key);
    setActionError(null);
    try {
      await fn();
      await onGroupMutated?.();
    } catch (err) {
      setActionError(formatTeamActionError(err));
    } finally {
      busyRef.current = false;
      setBusyKey(null);
    }
  };

  const handleStopGroup = () => runAction('stop', () => stopTeamGroup(client, group));
  const handleFinishNow = () => runAction('finish', () => finishTeamGroup(client, group));
  const handleExtendLimit = () => runAction('extend', () => extendTeamGroup(client, group));
  const handleRetryGroup = () => runAction('retry', () => retryTeamGroup(client, group));

  const handleAnswerQuestion = async (task: TeamTask) => {
    if (!task.question) return;
    const tokenId = task.question.token_id;
    const answer = (answersByToken[tokenId] || '').trim();
    if (!answer) {
      setActionError({ userMessage: 'Write an answer first.', rawDetail: '' });
      return;
    }
    await runAction(`answer:${tokenId}`, async () => {
      await answerTeamQuestion(client, tokenId, answer);
      setAnswersByToken((prev) => ({ ...prev, [tokenId]: '' }));
    });
  };

  const handleDecision = async (task: TeamTask, action: ApprovalResolveAction) => {
    if (!task.approval) return;
    const tokenId = task.approval.token_id;
    await runAction(`approval:${tokenId}:${action}`, () =>
      resolveTeamApproval(client, tokenId, action, approvals, onResolveApproval),
    );
  };

  const handleMergeWorktree = (task: TeamTask) =>
    task.child_id
      ? runAction(`merge:${task.child_id}`, () =>
          mergeTeamChanges(client, group, task.child_id, 'squash', deviceId),
        )
      : Promise.resolve();

  const handleDiscardWorktree = (task: TeamTask) =>
    task.child_id
      ? runAction(`discard:${task.child_id}`, () =>
          discardTeamChanges(client, group, task.child_id, deviceId),
        )
      : Promise.resolve();

  const handleReadPrivate = async (task: TeamTask) => {
    if (onOpenTask) {
      onOpenTask(group.id, task.position);
      return;
    }
    if (!task.child_id) return;
    await runAction(`read:${task.child_id}`, async () => {
      const detail = await client.getTeamTaskDetail(task.child_id, 50);
      setInlinePrivateOutput({
        title: task.title,
        output: detail.output || task.preview || 'No output saved.',
      });
    });
  };

  const mappedTasks: WorkCardTask[] = tasks.map((task) => {
    const personaName = visibleTaskPersonaName(task);
    const errInfo = task.error ? formatTeamErrorMessage(task.error) : null;
    let detail: string | undefined;
    if (errInfo && errInfo.text) {
      detail = errInfo.text;
    } else if (task.question) {
      detail = 'Waiting for your answer';
    } else if (task.approval) {
      detail = 'Waiting for permission';
    } else if (task.state === 'running') {
      const focus = formatTeamFocusTool(task.focus_tool);
      const elapsed = formatTeamDuration(task.started_at, task.completed_at);
      detail = elapsed ? `${focus}, ${elapsed}` : focus;
    } else if (task.state === 'waiting') {
      detail = 'Starts in a moment';
    } else if (task.changes?.state === 'ready') {
      const n = task.changes.files;
      detail = n > 0 ? `${n} ${n === 1 ? 'file' : 'files'} changed, in a separate copy` : 'Changes ready';
    } else if (task.private && task.state === 'done') {
      detail = 'Saved locally';
    } else if (task.preview && !task.private) {
      detail = task.preview;
    }

    return {
      id: `${group.id}-${task.position}`,
      title: task.title,
      state: mapTeamTaskState(task),
      personaName,
      detail,
      isPrivate: task.private && !allPrivate,
      onSelect: onOpenTask ? () => onOpenTask(group.id, task.position) : undefined,
    };
  });

  const groupState = (group.state || '').toLowerCase();
  const doneCount = group.counts?.done ?? tasks.filter((t) => t.state === 'done').length;

  let primaryAction: WorkCardAction | undefined;
  const secondaryActions: WorkCardSecondaryAction[] = [];

  if ((groupState === 'working' || groupState === 'checking') && group.queued) {
    secondaryActions.push({
      label: 'Stop',
      variant: 'line',
      busy: busyKey === 'stop',
      disabled: isAnyBusy && busyKey !== 'stop',
      testId: `work-card-stop-${group.id}`,
      onClick: handleStopGroup,
    });
  } else if (groupState === 'checking') {
    secondaryActions.push({
      label: 'Show it now',
      variant: 'line',
      busy: busyKey === 'finish',
      disabled: isAnyBusy && busyKey !== 'finish',
      testId: `work-card-finish-${group.id}`,
      onClick: handleFinishNow,
    });
    secondaryActions.push({
      label: 'Stop',
      variant: 'line',
      busy: busyKey === 'stop',
      disabled: isAnyBusy && busyKey !== 'stop',
      testId: `work-card-stop-${group.id}`,
      onClick: handleStopGroup,
    });
  } else if (groupState === 'working') {
    secondaryActions.push({
      label: 'Stop',
      variant: 'line',
      busy: busyKey === 'stop',
      disabled: isAnyBusy && busyKey !== 'stop',
      testId: `work-card-stop-${group.id}`,
      onClick: handleStopGroup,
    });
  } else if (groupState === 'paused_limit') {
    primaryAction = {
      label: 'Allow $1 more',
      busy: busyKey === 'extend',
      disabled: isAnyBusy && busyKey !== 'extend',
      testId: `work-card-extend-${group.id}`,
      onClick: handleExtendLimit,
    };
    secondaryActions.push({
      label: doneCount > 0 ? `Finish with these ${doneCount}` : 'Finish now',
      variant: 'line',
      busy: busyKey === 'finish',
      disabled: isAnyBusy && busyKey !== 'finish',
      testId: `work-card-finish-${group.id}`,
      onClick: handleFinishNow,
    });
  } else if (groupState === 'partial' || groupState === 'failed') {
    if (!isSynthetic) {
      primaryAction = {
        label: 'Try again',
        busy: busyKey === 'retry',
        disabled: isAnyBusy && busyKey !== 'retry',
        testId: `work-card-retry-${group.id}`,
        onClick: handleRetryGroup,
      };
    }
  } else if (groupState === 'cancelled') {
    if (!isSynthetic) {
      secondaryActions.push({
        label: 'Continue',
        variant: 'line',
        busy: busyKey === 'retry',
        disabled: isAnyBusy && busyKey !== 'retry',
        testId: `work-card-continue-${group.id}`,
        onClick: handleRetryGroup,
      });
    }
  }

  if (readablePrivateTasks.length > 0) {
    const targetPrivate = readablePrivateTasks[0];
    secondaryActions.push({
      label: 'Read',
      variant: 'line',
      busy: busyKey === `read:${targetPrivate.child_id}`,
      disabled: isAnyBusy && busyKey !== `read:${targetPrivate.child_id}`,
      testId: `work-card-read-private-${group.id}`,
      onClick: () => handleReadPrivate(targetPrivate),
    });
  }

  if (showSessionName && group.session_id && onOpenChat) {
    secondaryActions.push({
      label: 'Open chat',
      variant: 'ghost',
      onClick: () => onOpenChat(group.session_id),
    });
  }

  const elapsed = formatTeamDuration(group.created_at, group.completed_at);
  const costLabel = group.cost_known
    ? group.spent_micros > 0
      ? formatMicrosUsd(group.spent_micros)
      : elapsed || undefined
    : elapsed || undefined;

  const progressParts: string[] = [];
  if (showSessionName && group.session_title) {
    progressParts.push(group.session_title);
  }
  if (group.counts?.total > 1 && groupState === 'working') {
    progressParts.push(`${doneCount} of ${group.counts.total} done`);
  }
  const progressLabel = progressParts.length > 0 ? progressParts.join(' · ') : undefined;

  const questionTasks = tasks.filter((t) => Boolean(t.question));
  const approvalTasks = tasks.filter((t) => Boolean(t.approval));
  const failedWithError = tasks.filter((t) => Boolean(t.error));
  const showTechDetails =
    presentation.hasUnknownError ||
    (settled && failedWithError.length > 0) ||
    Boolean(actionError?.rawDetail);

  const wrapClasses = ['team-work-card-wrap', highlighted ? 'team-work-card-highlight' : '']
    .filter(Boolean)
    .join(' ');

  return (
    <div
      ref={wrapRef}
      className={wrapClasses}
      data-testid={`team-work-card-${group.id}`}
      data-group-id={group.id}
    >
      <FoundationWorkCard
        title={group.title || presentation.headline}
        state={presentation.cardState}
        stateLabel={presentation.stateLabel}
        summary={presentation.summary || undefined}
        progressLabel={progressLabel}
        costLabel={costLabel}
        checkStatus={checkStatus}
        checkSummary={group.check?.summary || undefined}
        isPrivate={allPrivate}
        tasks={mappedTasks}
        headerAction={
          onOpenTask
            ? {
                label: 'Details',
                ariaLabel: `Open details for ${group.title || 'work'}`,
                onClick: () => onOpenTask(group.id, firstPosition),
              }
            : undefined
        }
        primaryAction={primaryAction}
        secondaryActions={secondaryActions}
      />

      {questionTasks.map((task) => {
        if (!task.question) return null;
        const tokenId = task.question.token_id;
        return (
          <TeamQuestionBlock
            key={tokenId}
            tokenId={tokenId}
            questionText={task.question.text}
            sourceName={visibleTaskPersonaName(task) || task.title}
            inputLabel={`Answer for ${task.title}`}
            value={answersByToken[tokenId] || ''}
            busy={busyKey === `answer:${tokenId}`}
            disabled={isAnyBusy && busyKey !== `answer:${tokenId}`}
            wrapTestId={`team-question-${tokenId}`}
            submitTestId={`team-question-submit-${tokenId}`}
            onChange={(val) => setAnswersByToken((prev) => ({ ...prev, [tokenId]: val }))}
            onSubmit={() => void handleAnswerQuestion(task)}
          />
        );
      })}

      {approvalTasks.map((task) => {
        if (!task.approval) return null;
        const tokenId = task.approval.token_id;
        const fullCard = approvals.find((a) => a.token_id === tokenId);
        return (
          <TeamApprovalBlock
            key={tokenId}
            title={fullCard?.ask?.title || task.approval.summary}
            body={fullCard?.ask?.detail}
            sourceName={visibleTaskPersonaName(task) || task.title}
            allowBusy={busyKey === `approval:${tokenId}:approve`}
            denyBusy={busyKey === `approval:${tokenId}:reject`}
            disabled={isAnyBusy && !busyKey?.startsWith(`approval:${tokenId}:`)}
            testId={`team-approval-${tokenId}`}
            allowTestId={`team-approval-allow-${tokenId}`}
            denyTestId={`team-approval-deny-${tokenId}`}
            onAllow={() => void handleDecision(task, 'approve')}
            onDeny={() => void handleDecision(task, 'reject')}
          />
        );
      })}

      {readyWorktreeTasks.map((task) => (
        <TeamWorktreeActions
          key={`wt-${task.child_id}`}
          files={task.changes.files}
          branch={task.changes.branch}
          mergeBusy={busyKey === `merge:${task.child_id}`}
          discardBusy={busyKey === `discard:${task.child_id}`}
          disabled={isAnyBusy && !busyKey?.endsWith(`:${task.child_id}`)}
          testId={`team-worktree-${task.child_id}`}
          mergeTestId={`team-merge-${task.child_id}`}
          diffTestId={`team-diff-${task.child_id}`}
          discardTestId={`team-discard-${task.child_id}`}
          onMerge={() => void handleMergeWorktree(task)}
          onDiff={onInspectWorktreeDiff ? (branch) => onInspectWorktreeDiff(branch, group.session_id) : undefined}
          onDiscard={() => void handleDiscardWorktree(task)}
        />
      ))}

      {inlinePrivateOutput ? (
        <div className="team-private-reader" data-testid={`team-private-output-${group.id}`}>
          <div className="team-private-reader-head">
            <span className="ui-work-chip">
              <LockIcon size={12} />
              <span>Kept on this computer</span>
            </span>
            <Button
              variant="ghost"
              size="sm"
              onClick={() => setInlinePrivateOutput(null)}
            >
              Close
            </Button>
          </div>
          <div className="team-private-reader-body">{inlinePrivateOutput.output}</div>
        </div>
      ) : null}

      {actionError ? (
        <div className="team-action-error" role="alert">
          {actionError.userMessage}
        </div>
      ) : null}

      {showTechDetails ? (
        <details className="team-tech-details" data-testid="team-technical-details">
          <summary className="team-tech-summary">Technical details</summary>
          <div className="team-tech-body">
            <div>Group: {group.id} (round {group.round})</div>
            {failedWithError.map((t) => (
              <div key={t.position}>
                {t.title}: {t.error?.code || 'unknown'} — {t.error?.message || 'no detail'}
              </div>
            ))}
            {actionError?.rawDetail ? <div>Last error: {actionError.rawDetail}</div> : null}
          </div>
        </details>
      ) : null}
    </div>
  );
}
