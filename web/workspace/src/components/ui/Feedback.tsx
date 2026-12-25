import { useId, type MouseEvent, type ReactNode } from 'react';
import { AlertTriangleIcon, UsersIcon } from '../Icons';
import { Button } from './Button';

export interface SkeletonProps {
  rows?: number;
  showAvatar?: boolean;
  label?: string;
  className?: string;
  testId?: string;
}

const PRIMARY_WIDTH_CLASSES = [
  'ui-skeleton-line-wide',
  'ui-skeleton-line-medium',
  'ui-skeleton-line-wide',
] as const;

const SECONDARY_WIDTH_CLASSES = [
  'ui-skeleton-line-short',
  'ui-skeleton-line-medium',
  'ui-skeleton-line-short',
] as const;

export function Skeleton({
  rows = 3,
  showAvatar = true,
  label = 'Loading',
  className,
  testId,
}: SkeletonProps) {
  const safeRows = Math.max(1, rows);
  const classes = ['ui-skeleton', className ?? ''].filter(Boolean).join(' ');

  return (
    <div
      role="status"
      aria-label={label}
      aria-busy="true"
      className={classes}
      data-feedback-kind="loading"
      data-testid={testId}
    >
      {Array.from({ length: safeRows }, (_, index) => {
        const primaryWidth = PRIMARY_WIDTH_CLASSES[index % PRIMARY_WIDTH_CLASSES.length];
        const secondaryWidth = SECONDARY_WIDTH_CLASSES[index % SECONDARY_WIDTH_CLASSES.length];
        return (
          <div key={index} className="ui-skeleton-row" aria-hidden="true">
            {showAvatar ? <span className="ui-skeleton-avatar" /> : null}
            <div className="ui-skeleton-lines">
              <span className={`ui-skeleton-line ${primaryWidth}`} />
              <span className={`ui-skeleton-line ${secondaryWidth}`} />
            </div>
          </div>
        );
      })}
    </div>
  );
}

export interface EmptyStateAction {
  label: string;
  onClick?: (event: MouseEvent<HTMLButtonElement>) => void | Promise<void>;
  busy?: boolean;
  disabled?: boolean;
  disabledReason?: string;
}

export interface EmptyStateProps {
  title: string;
  description?: string;
  icon?: ReactNode;
  action?: EmptyStateAction;
  className?: string;
  testId?: string;
}

export function EmptyState({
  title,
  description,
  icon,
  action,
  className,
  testId,
}: EmptyStateProps) {
  const titleId = useId();
  const classes = ['ui-feedback-card', 'ui-feedback-empty', className ?? '']
    .filter(Boolean)
    .join(' ');

  return (
    <section
      className={classes}
      aria-labelledby={titleId}
      data-feedback-kind="empty"
      data-testid={testId}
    >
      <div className="ui-feedback-header">
        <span className="ui-feedback-icon ui-feedback-icon-neutral" aria-hidden="true">
          {icon ?? <UsersIcon size={20} />}
        </span>
        <div className="ui-feedback-heading">
          <h2 id={titleId} className="ui-feedback-title">
            {title}
          </h2>
          {description ? <p className="ui-feedback-description">{description}</p> : null}
        </div>
      </div>
      {action ? (
        <div className="ui-card-actions">
          <Button
            variant="line"
            size="md"
            busy={action.busy}
            disabled={action.disabled}
            disabledReason={action.disabledReason}
            onClick={action.onClick}
          >
            {action.label}
          </Button>
        </div>
      ) : null}
    </section>
  );
}

function WifiOffIcon() {
  return (
    <svg
      width={20}
      height={20}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={1.8}
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <path d="M3 3l18 18M8.5 15.5a5 5 0 0 1 7 0M5.5 12.2a9.5 9.5 0 0 1 4-2.3M14.5 9.9a9.5 9.5 0 0 1 4 2.3M12 19h.01" />
    </svg>
  );
}

export type LoadErrorVariant = 'failed' | 'offline';

export interface LoadErrorProps {
  variant?: LoadErrorVariant;
  title?: string;
  description?: string;
  lastUpdated?: string;
  retryLabel?: string;
  retryBusy?: boolean;
  onRetry?: (event: MouseEvent<HTMLButtonElement>) => void | Promise<void>;
  className?: string;
  testId?: string;
}

export function LoadError({
  variant = 'failed',
  title,
  description,
  lastUpdated,
  retryLabel = 'Try again',
  retryBusy = false,
  onRetry,
  className,
  testId,
}: LoadErrorProps) {
  const titleId = useId();
  const isOffline = variant === 'offline';
  const resolvedTitle = title ?? (isOffline ? "Can't reach Aura" : "Couldn't load this right now");
  const classes = [
    'ui-feedback-card',
    isOffline ? 'ui-feedback-offline' : 'ui-feedback-failed',
    className ?? '',
  ]
    .filter(Boolean)
    .join(' ');

  return (
    <section
      role={isOffline ? 'status' : 'alert'}
      aria-labelledby={titleId}
      className={classes}
      data-feedback-kind={variant}
      data-testid={testId}
    >
      <div className="ui-feedback-header">
        <span
          className={
            isOffline
              ? 'ui-feedback-icon ui-feedback-icon-warn'
              : 'ui-feedback-icon ui-feedback-icon-danger'
          }
          aria-hidden="true"
        >
          {isOffline ? <WifiOffIcon /> : <AlertTriangleIcon size={20} />}
        </span>
        <div className="ui-feedback-heading">
          <span
            className={
              isOffline
                ? 'ui-feedback-badge ui-feedback-badge-warn'
                : 'ui-feedback-badge ui-feedback-badge-danger'
            }
          >
            {isOffline ? 'Offline' : 'Problem loading'}
          </span>
          <h2 id={titleId} className="ui-feedback-title">
            {resolvedTitle}
          </h2>
          {description ? <p className="ui-feedback-description">{description}</p> : null}
          {isOffline && lastUpdated ? (
            <p className="ui-feedback-time">Last updated {lastUpdated}</p>
          ) : null}
        </div>
      </div>
      {onRetry ? (
        <div className="ui-card-actions">
          <Button variant="solid" size="md" busy={retryBusy} onClick={onRetry}>
            {retryLabel}
          </Button>
        </div>
      ) : null}
    </section>
  );
}
