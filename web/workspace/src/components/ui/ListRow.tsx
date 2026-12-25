import type { ReactNode } from 'react';
import { AlertTriangleIcon, ShieldAlertIcon } from '../Icons';

export type ListRowState = 'normal' | 'failed' | 'needs_you';

export interface ListRowProps {
  title: string;
  meta?: string;
  state?: ListRowState;
  statusLabel?: string;
  icon?: ReactNode;
  action?: ReactNode;
  onClick?: () => void;
  ariaLabel?: string;
  className?: string;
  testId?: string;
}

const DEFAULT_STATUS_LABEL: Record<Exclude<ListRowState, 'normal'>, string> = {
  failed: 'Failed',
  needs_you: 'Needs you',
};

export function ListRow({
  title,
  meta,
  state = 'normal',
  statusLabel,
  icon,
  action,
  onClick,
  ariaLabel,
  className,
  testId,
}: ListRowProps) {
  const rowClasses = [
    'ui-list-row',
    state === 'failed' ? 'ui-list-row-failed' : '',
    state === 'needs_you' ? 'ui-list-row-needs-you' : '',
    className ?? '',
  ]
    .filter(Boolean)
    .join(' ');

  const resolvedStatus = state === 'normal' ? undefined : (statusLabel ?? DEFAULT_STATUS_LABEL[state]);

  const content = (
    <>
      <span className="ui-list-row-header">
        <span className="ui-list-row-title">{title}</span>
        {state === 'failed' ? (
          <span className="ui-list-row-status ui-list-row-status-failed">
            <AlertTriangleIcon size={14} />
            <span>{resolvedStatus}</span>
          </span>
        ) : null}
        {state === 'needs_you' ? (
          <span className="ui-list-row-status ui-list-row-status-needs-you">
            <ShieldAlertIcon size={14} />
            <span>{resolvedStatus}</span>
          </span>
        ) : null}
      </span>
      {meta ? <span className="ui-list-row-meta">{meta}</span> : null}
    </>
  );

  const hasGroupLabel = Boolean(!onClick && ariaLabel);

  return (
    <div
      className={rowClasses}
      data-row-state={state}
      data-testid={testId}
      role={hasGroupLabel ? 'group' : undefined}
      aria-label={hasGroupLabel ? ariaLabel : undefined}
    >
      {icon ? (
        <span className="ui-list-row-icon" aria-hidden="true">
          {icon}
        </span>
      ) : null}
      {onClick ? (
        <button
          type="button"
          className="ui-list-row-trigger"
          onClick={onClick}
          aria-label={ariaLabel}
        >
          {content}
        </button>
      ) : (
        <div className="ui-list-row-main">{content}</div>
      )}
      {action ? <div className="ui-list-row-action">{action}</div> : null}
    </div>
  );
}
