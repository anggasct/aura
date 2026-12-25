import { useId, type MouseEvent } from 'react';
import { MessageSquareIcon, ShieldLockIcon } from '../Icons';
import { Button } from './Button';

export type AttentionCardKind = 'question' | 'permission';

export interface AttentionCardAction {
  label: string;
  onClick?: (event: MouseEvent<HTMLButtonElement>) => void | Promise<void>;
  busy?: boolean;
  busyLabel?: string;
  disabled?: boolean;
  disabledReason?: string;
  ariaLabel?: string;
  testId?: string;
}

export interface AttentionCardSecondaryAction extends AttentionCardAction {
  variant?: 'line' | 'ghost' | 'danger';
}

export interface AttentionCardProps {
  kind: AttentionCardKind;
  title: string;
  body?: string;
  source?: string;
  badgeLabel?: string;
  details?: readonly string[];
  helperText?: string;
  primaryAction?: AttentionCardAction;
  secondaryActions?: readonly AttentionCardSecondaryAction[];
  className?: string;
  testId?: string;
}

const DEFAULT_BADGE: Record<AttentionCardKind, string> = {
  question: 'Question',
  permission: 'Permission needed',
};

export function AttentionCard({
  kind,
  title,
  body,
  source,
  badgeLabel,
  details,
  helperText,
  primaryAction,
  secondaryActions,
  className,
  testId,
}: AttentionCardProps) {
  const titleId = useId();
  const badge = badgeLabel ?? DEFAULT_BADGE[kind];
  const cardClasses = ['ui-attention-card', className ?? ''].filter(Boolean).join(' ');
  const hasActions = Boolean(primaryAction || (secondaryActions && secondaryActions.length > 0));

  return (
    <section
      className={cardClasses}
      aria-labelledby={titleId}
      data-attention-kind={kind}
      data-testid={testId}
    >
      <div className="ui-attention-chrome">
        <span className="ui-attention-badge">
          {kind === 'permission' ? <ShieldLockIcon size={14} /> : <MessageSquareIcon size={14} />}
          <span>{badge}</span>
        </span>
        {source ? <span className="ui-attention-source">{source}</span> : null}
      </div>

      <div className="ui-attention-body">
        <span className="ui-attention-icon" aria-hidden="true">
          {kind === 'permission' ? <ShieldLockIcon size={20} /> : <MessageSquareIcon size={20} />}
        </span>
        <div className="ui-attention-copy">
          <h2 id={titleId} className="ui-attention-title">
            {title}
          </h2>
          {body ? <p className="ui-attention-text">{body}</p> : null}
          {details && details.length > 0 ? (
            <ul className="ui-attention-details">
              {details.map((line, index) => (
                <li key={index}>{line}</li>
              ))}
            </ul>
          ) : null}
        </div>
      </div>

      {hasActions ? (
        <div className="ui-card-actions">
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
        </div>
      ) : null}

      {helperText ? <p className="ui-attention-helper">{helperText}</p> : null}
    </section>
  );
}
