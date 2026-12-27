import { useId, useRef, type KeyboardEvent, type MouseEvent, type ReactNode } from 'react';

export type ButtonVariant = 'solid' | 'line' | 'ghost' | 'danger';
export type ButtonSize = 'sm' | 'md';

export interface ButtonProps {
  children: ReactNode;
  variant?: ButtonVariant;
  size?: ButtonSize;
  busy?: boolean;
  busyLabel?: string;
  disabled?: boolean;
  disabledReason?: string;
  icon?: ReactNode;
  fullWidth?: boolean;
  type?: 'button' | 'submit' | 'reset';
  onClick?: (event: MouseEvent<HTMLButtonElement>) => void | Promise<void>;
  onKeyDown?: (event: KeyboardEvent<HTMLButtonElement>) => void;
  ariaLabel?: string;
  ariaExpanded?: boolean;
  className?: string;
  testId?: string;
  id?: string;
  name?: string;
}

const VARIANT_CLASS: Record<ButtonVariant, string> = {
  solid: 'ui-btn-solid',
  line: 'ui-btn-line',
  ghost: 'ui-btn-ghost',
  danger: 'ui-btn-danger',
};

const SIZE_CLASS: Record<ButtonSize, string> = {
  sm: 'ui-btn-sm',
  md: 'ui-btn-md',
};

export function Button({
  children,
  variant = 'line',
  size = 'md',
  busy = false,
  busyLabel,
  disabled = false,
  disabledReason,
  icon,
  fullWidth = false,
  type = 'button',
  onClick,
  onKeyDown,
  ariaLabel,
  ariaExpanded,
  className,
  testId,
  id,
  name,
}: ButtonProps) {
  const reasonId = useId();
  const inFlightRef = useRef(false);

  const trimmedReason = disabledReason?.trim();
  const hasDisabledReason = Boolean(disabled && trimmedReason);
  const isBlocked = Boolean(busy || disabled);
  const nativeDisabled = Boolean(busy || (disabled && !hasDisabledReason));

  const handleClick = (event: MouseEvent<HTMLButtonElement>) => {
    if (isBlocked || inFlightRef.current) {
      event.preventDefault();
      event.stopPropagation();
      return;
    }
    if (!onClick) return;
    const result = onClick(event);
    if (result && typeof result.then === 'function') {
      inFlightRef.current = true;
      void result.then(
        () => {
          inFlightRef.current = false;
        },
        () => {
          inFlightRef.current = false;
        },
      );
    }
  };

  const handleKeyDown = (event: KeyboardEvent<HTMLButtonElement>) => {
    if ((isBlocked || inFlightRef.current) && (event.key === 'Enter' || event.key === ' ')) {
      event.preventDefault();
      event.stopPropagation();
      return;
    }
    onKeyDown?.(event);
  };

  const buttonClasses = [
    'ui-btn',
    VARIANT_CLASS[variant],
    SIZE_CLASS[size],
    fullWidth ? 'ui-btn-full' : '',
    className ?? '',
  ]
    .filter(Boolean)
    .join(' ');

  const buttonEl = (
    <button
      id={id}
      name={name}
      type={type}
      className={buttonClasses}
      disabled={nativeDisabled}
      aria-busy={busy ? 'true' : undefined}
      aria-disabled={isBlocked ? 'true' : undefined}
      aria-describedby={hasDisabledReason ? reasonId : undefined}
      aria-label={ariaLabel}
      aria-expanded={ariaExpanded}
      title={hasDisabledReason ? trimmedReason : undefined}
      data-testid={testId}
      onClick={handleClick}
      onKeyDown={handleKeyDown}
    >
      {icon ? <span className="ui-btn-icon" aria-hidden="true">{icon}</span> : null}
      <span>{busy && busyLabel ? busyLabel : children}</span>
    </button>
  );

  if (!hasDisabledReason) {
    return buttonEl;
  }

  return (
    <span className={fullWidth ? 'ui-btn-wrap ui-btn-wrap-full' : 'ui-btn-wrap'}>
      {buttonEl}
      <span id={reasonId} className="ui-btn-reason">
        {trimmedReason}
      </span>
    </span>
  );
}
