import { useId, type MouseEvent, type ReactNode } from 'react';
import {
  AlertTriangleIcon,
  CheckCircleIcon,
  ClockBellIcon,
  LockIcon,
  ShieldAlertIcon,
  StopCircleIcon,
} from '../Icons';
import { Button } from './Button';

export type WorkCardState =
  | 'working'
  | 'queued'
  | 'needs_you'
  | 'checking'
  | 'changes_ready'
  | 'done'
  | 'partial'
  | 'mixed'
  | 'paused_limit'
  | 'failed'
  | 'cancelled';

export type WorkTaskState =
  | 'waiting'
  | 'starting'
  | 'running'
  | 'needs_you'
  | 'paused'
  | 'done'
  | 'failed'
  | 'cancelled'
  | 'skipped';

export type WorkCardCheckStatus = 'approved' | 'changes_requested' | 'unavailable';

export interface WorkCardTask {
  id: string;
  title: string;
  state: WorkTaskState;
  personaName?: string;
  detail?: string;
  statusLabel?: string;
  isPrivate?: boolean;
  onSelect?: () => void;
}

export interface WorkCardAction {
  label: string;
  onClick?: (event: MouseEvent<HTMLButtonElement>) => void | Promise<void>;
  busy?: boolean;
  busyLabel?: string;
  disabled?: boolean;
  disabledReason?: string;
  ariaLabel?: string;
  testId?: string;
}

export interface WorkCardSecondaryAction extends WorkCardAction {
  variant?: 'line' | 'ghost' | 'danger';
}

export interface WorkCardHeaderAction {
  label: string;
  onClick: () => void;
  ariaLabel?: string;
}

export interface WorkCardProps {
  title: string;
  state: WorkCardState;
  stateLabel?: string;
  summary?: string;
  progressLabel?: string;
  costLabel?: string;
  checkStatus?: WorkCardCheckStatus;
  checkSummary?: string;
  isPrivate?: boolean;
  tasks?: readonly WorkCardTask[];
  headerAction?: WorkCardHeaderAction;
  primaryAction?: WorkCardAction;
  secondaryActions?: readonly WorkCardSecondaryAction[];
  className?: string;
  testId?: string;
}

function SearchCheckIcon() {
  return (
    <svg
      width={15}
      height={15}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={1.8}
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <circle cx="11" cy="11" r="7" />
      <path d="M20 20l-4-4" />
    </svg>
  );
}

function PauseIcon() {
  return (
    <svg
      width={15}
      height={15}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={1.8}
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <path d="M9 6v12M15 6v12" />
    </svg>
  );
}

function SkipIcon() {
  return (
    <svg
      width={15}
      height={15}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={1.8}
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <circle cx="12" cy="12" r="9" />
      <path d="M8 12h8" />
    </svg>
  );
}

interface StatusPresentation {
  toneClass: string;
  label: string;
  icon: ReactNode;
}

function groupStatusPresentation(state: WorkCardState, override?: string): StatusPresentation {
  switch (state) {
    case 'working':
      return {
        toneClass: 'ui-work-status-ok',
        label: override ?? 'Working',
        icon: <span className="ui-status-dot" aria-hidden="true" />,
      };
    case 'queued':
      return {
        toneClass: 'ui-work-status-muted',
        label: override ?? 'Starts in a moment',
        icon: <ClockBellIcon size={15} />,
      };
    case 'needs_you':
      return {
        toneClass: 'ui-work-status-warn',
        label: override ?? 'Needs you',
        icon: <ShieldAlertIcon size={15} />,
      };
    case 'checking':
      return {
        toneClass: 'ui-work-status-muted',
        label: override ?? 'Checking',
        icon: <SearchCheckIcon />,
      };
    case 'changes_ready':
      return {
        toneClass: 'ui-work-status-ok',
        label: override ?? 'Changes ready',
        icon: <CheckCircleIcon size={15} />,
      };
    case 'done':
      return {
        toneClass: 'ui-work-status-ok',
        label: override ?? 'Done',
        icon: <CheckCircleIcon size={15} />,
      };
    case 'partial':
    case 'mixed':
      return {
        toneClass: 'ui-work-status-warn',
        label: override ?? 'Partially ready',
        icon: <AlertTriangleIcon size={15} />,
      };
    case 'paused_limit':
      return {
        toneClass: 'ui-work-status-warn',
        label: override ?? 'Paused at limit',
        icon: <PauseIcon />,
      };
    case 'failed':
      return {
        toneClass: 'ui-work-status-danger',
        label: override ?? 'Failed',
        icon: <AlertTriangleIcon size={15} />,
      };
    case 'cancelled':
      return {
        toneClass: 'ui-work-status-muted',
        label: override ?? 'Stopped',
        icon: <StopCircleIcon size={15} />,
      };
  }
}

function taskStatusPresentation(state: WorkTaskState, override?: string): StatusPresentation {
  switch (state) {
    case 'running':
      return {
        toneClass: 'ui-work-status-ok',
        label: override ?? 'Working',
        icon: <span className="ui-status-dot" aria-hidden="true" />,
      };
    case 'starting':
      return {
        toneClass: 'ui-work-status-ok',
        label: override ?? 'Starting',
        icon: <span className="ui-status-dot" aria-hidden="true" />,
      };
    case 'waiting':
      return {
        toneClass: 'ui-work-status-muted',
        label: override ?? 'Waiting',
        icon: <ClockBellIcon size={14} />,
      };
    case 'needs_you':
      return {
        toneClass: 'ui-work-status-warn',
        label: override ?? 'Needs you',
        icon: <ShieldAlertIcon size={14} />,
      };
    case 'paused':
      return {
        toneClass: 'ui-work-status-warn',
        label: override ?? 'Paused',
        icon: <PauseIcon />,
      };
    case 'done':
      return {
        toneClass: 'ui-work-status-ok',
        label: override ?? 'Done',
        icon: <CheckCircleIcon size={14} />,
      };
    case 'failed':
      return {
        toneClass: 'ui-work-status-danger',
        label: override ?? 'Failed',
        icon: <AlertTriangleIcon size={14} />,
      };
    case 'cancelled':
      return {
        toneClass: 'ui-work-status-muted',
        label: override ?? 'Stopped',
        icon: <StopCircleIcon size={14} />,
      };
    case 'skipped':
      return {
        toneClass: 'ui-work-status-muted',
        label: override ?? 'Skipped',
        icon: <SkipIcon />,
      };
  }
}

function checkBannerDetails(status: WorkCardCheckStatus): {
  toneClass: string;
  label: string;
  icon: ReactNode;
} {
  switch (status) {
    case 'approved':
      return {
        toneClass: 'ui-work-check-approved',
        label: 'Checked',
        icon: <CheckCircleIcon size={16} />,
      };
    case 'changes_requested':
      return {
        toneClass: 'ui-work-check-changes',
        label: 'Check found issues',
        icon: <AlertTriangleIcon size={16} />,
      };
    case 'unavailable':
      return {
        toneClass: 'ui-work-check-unavailable',
        label: 'Not checked',
        icon: <ClockBellIcon size={16} />,
      };
  }
}

export function WorkCard({
  title,
  state,
  stateLabel,
  summary,
  progressLabel,
  costLabel,
  checkStatus,
  checkSummary,
  isPrivate = false,
  tasks,
  headerAction,
  primaryAction,
  secondaryActions,
  className,
  testId,
}: WorkCardProps) {
  const titleId = useId();
  const groupStatus = groupStatusPresentation(state, stateLabel);
  const checkBanner = checkStatus ? checkBannerDetails(checkStatus) : undefined;
  const hasActions = Boolean(primaryAction || (secondaryActions && secondaryActions.length > 0));

  const cardClasses = [
    'ui-work-card',
    state === 'needs_you' || state === 'paused_limit' ? 'ui-work-card-needs-you' : '',
    state === 'failed' ? 'ui-work-card-failed' : '',
    className ?? '',
  ]
    .filter(Boolean)
    .join(' ');

  return (
    <section
      className={cardClasses}
      aria-labelledby={titleId}
      data-work-state={state}
      data-testid={testId}
    >
      <div className="ui-work-card-header">
        <div className="ui-work-card-heading">
          <div className="ui-work-card-title-row">
            <h2 id={titleId} className="ui-work-card-title">
              {title}
            </h2>
            <span className={`ui-work-status ${groupStatus.toneClass}`}>
              {groupStatus.icon}
              <span>{groupStatus.label}</span>
            </span>
          </div>
          {progressLabel || costLabel || isPrivate ? (
            <div className="ui-work-card-meta-row">
              {progressLabel ? <span>{progressLabel}</span> : null}
              {costLabel ? <span>{costLabel}</span> : null}
              {isPrivate ? (
                <span className="ui-work-chip">
                  <LockIcon size={12} />
                  <span>Kept on this computer</span>
                </span>
              ) : null}
            </div>
          ) : null}
        </div>
        {headerAction ? (
          <Button
            variant="ghost"
            size="sm"
            ariaLabel={headerAction.ariaLabel}
            onClick={headerAction.onClick}
          >
            {headerAction.label}
          </Button>
        ) : null}
      </div>

      {summary ? <p className="ui-work-card-summary">{summary}</p> : null}

      {checkBanner ? (
        <div className={`ui-work-check ${checkBanner.toneClass}`}>
          {checkBanner.icon}
          <div className="ui-work-check-body">
            <span className="ui-work-check-label">{checkBanner.label}</span>
            {checkSummary ? <span className="ui-work-check-summary">{checkSummary}</span> : null}
          </div>
        </div>
      ) : null}

      {tasks && tasks.length > 0 ? (
        <ul className="ui-work-tasks">
          {tasks.map((task) => {
            const taskStatus = taskStatusPresentation(task.state, task.statusLabel);
            const subtitleParts = [task.personaName, task.detail].filter(Boolean).join(' · ');
            const taskBody = (
              <>
                <span className="ui-work-task-title">{task.title}</span>
                {subtitleParts ? <span className="ui-work-task-detail">{subtitleParts}</span> : null}
              </>
            );
            return (
              <li key={task.id} className="ui-work-task" data-task-state={task.state}>
                {task.onSelect ? (
                  <button
                    type="button"
                    className="ui-work-task-trigger"
                    onClick={task.onSelect}
                  >
                    {taskBody}
                  </button>
                ) : (
                  <div className="ui-work-task-main">{taskBody}</div>
                )}
                {task.isPrivate ? (
                  <span className="ui-work-chip">
                    <LockIcon size={12} />
                    <span>Kept on this computer</span>
                  </span>
                ) : null}
                <span className={`ui-work-status ${taskStatus.toneClass}`}>
                  {taskStatus.icon}
                  <span>{taskStatus.label}</span>
                </span>
              </li>
            );
          })}
        </ul>
      ) : null}

      {hasActions ? (
        <div className="ui-card-actions">
          {primaryAction ? (
            <Button
              variant="solid"
              size="md"
              busy={primaryAction.busy}
              busyLabel={primaryAction.busyLabel}
              disabled={primaryAction.disabled}
              disabledReason={primaryAction.disabledReason}
              ariaLabel={primaryAction.ariaLabel}
              testId={primaryAction.testId}
              onClick={primaryAction.onClick}
            >
              {primaryAction.label}
            </Button>
          ) : null}
          {secondaryActions?.map((action, index) => (
            <Button
              key={`${action.label}-${index}`}
              variant={action.variant ?? 'line'}
              size="md"
              busy={action.busy}
              busyLabel={action.busyLabel}
              disabled={action.disabled}
              disabledReason={action.disabledReason}
              ariaLabel={action.ariaLabel}
              testId={action.testId}
              onClick={action.onClick}
            >
              {action.label}
            </Button>
          ))}
        </div>
      ) : null}
    </section>
  );
}
