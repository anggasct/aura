import { useState } from 'react';
import { AlertTriangleIcon } from '../../components/Icons';
import { Button } from '../../components/ui';
import { formatDollarAmountFromMicros, providerDisplayName } from '../auth/setupConfig';

export type BudgetLimitReason = 'daily' | 'monthly' | 'principal' | 'pool' | 'scope' | string;

export interface BudgetFailureInfo {
  code: 'budget_exhausted' | 'scope_budget_exhausted';
  reason: BudgetLimitReason;
  limitMicros: number;
  resetsAt?: string;
  provider?: string;
  keptMessageText?: string;
}

export interface BudgetLimitCardProps {
  failure: BudgetFailureInfo;
  onRaiseLimit?: (params: {
    period: 'daily' | 'monthly';
    nextLimitMicros: number;
    keptMessageText?: string;
  }) => Promise<void>;
  onOpenBudgetSettings?: () => void;
  onDismiss: () => void;
}

function formatMonthName(resetsAt?: string): string {
  try {
    const date = resetsAt ? new Date(resetsAt) : new Date();
    if (!Number.isNaN(date.getTime())) {
      return new Intl.DateTimeFormat('en-US', { month: 'long' }).format(date);
    }
  } catch {
  }
  return 'next month';
}

export function BudgetLimitCard({
  failure,
  onRaiseLimit,
  onOpenBudgetSettings,
  onDismiss,
}: BudgetLimitCardProps) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const reason = (failure.reason || '').toLowerCase();
  const providerName = providerDisplayName(failure.provider || '');
  const currentDollars = formatDollarAmountFromMicros(failure.limitMicros);
  const doubledMicros = failure.limitMicros > 0 ? failure.limitMicros * 2 : 20_000_000;
  const doubledDollars = formatDollarAmountFromMicros(doubledMicros);

  const isDaily = reason === 'daily';
  const isMonthly = reason === 'monthly';

  const handleRaise = async (period: 'daily' | 'monthly') => {
    if (!onRaiseLimit || busy) return;
    setError(null);
    setBusy(true);
    try {
      await onRaiseLimit({
        period,
        nextLimitMicros: doubledMicros,
        keptMessageText: failure.keptMessageText,
      });
      onDismiss();
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Unable to update your spending limit.');
    } finally {
      setBusy(false);
    }
  };

  if (isDaily) {
    return (
      <section className="budget-limit-card" role="region" aria-label="Spending limit reached" data-testid="budget-limit-card">
        <div className="budget-limit-header">
          <span className="budget-limit-icon" aria-hidden="true">
            <AlertTriangleIcon size={18} />
          </span>
          <h3 className="budget-limit-title">Today&apos;s {currentDollars} limit is reached</h3>
        </div>
        <p className="budget-limit-body">
          Nothing more goes to {providerName} until midnight unless you allow it. Your message is kept.
        </p>
        {error ? (
          <p className="budget-limit-body" role="alert">
            {error}
          </p>
        ) : null}
        <div className="budget-limit-actions">
          {onRaiseLimit ? (
            <Button
              variant="solid"
              size="md"
              busy={busy}
              busyLabel="Updating limit..."
              onClick={() => handleRaise('daily')}
              testId="budget-limit-raise-btn"
            >
              Raise to {doubledDollars} a day
            </Button>
          ) : null}
          <Button variant="line" size="md" disabled={busy} onClick={onDismiss} testId="budget-limit-dismiss-btn">
            Not now
          </Button>
        </div>
      </section>
    );
  }

  if (isMonthly) {
    const currentMonth = new Intl.DateTimeFormat('en-US', { month: 'long' }).format(new Date());
    const resetMonth = formatMonthName(failure.resetsAt);
    return (
      <section className="budget-limit-card" role="region" aria-label="Monthly spending limit reached" data-testid="budget-limit-card">
        <div className="budget-limit-header">
          <span className="budget-limit-icon" aria-hidden="true">
            <AlertTriangleIcon size={18} />
          </span>
          <h3 className="budget-limit-title">{currentMonth}&apos;s {currentDollars} limit is reached</h3>
        </div>
        <p className="budget-limit-body">
          Nothing more goes to {providerName} until {resetMonth} unless you allow it. Your message is kept.
        </p>
        {error ? (
          <p className="budget-limit-body" role="alert">
            {error}
          </p>
        ) : null}
        <div className="budget-limit-actions">
          {onRaiseLimit ? (
            <Button
              variant="solid"
              size="md"
              busy={busy}
              busyLabel="Updating limit..."
              onClick={() => handleRaise('monthly')}
              testId="budget-limit-raise-btn"
            >
              Raise to {doubledDollars} a month
            </Button>
          ) : null}
          <Button variant="line" size="md" disabled={busy} onClick={onDismiss} testId="budget-limit-dismiss-btn">
            Not now
          </Button>
        </div>
      </section>
    );
  }

  return (
    <section className="budget-limit-card" role="region" aria-label="Spending limit reached" data-testid="budget-limit-card">
      <div className="budget-limit-header">
        <span className="budget-limit-icon" aria-hidden="true">
          <AlertTriangleIcon size={18} />
        </span>
        <h3 className="budget-limit-title">A spending limit stopped this</h3>
      </div>
      <p className="budget-limit-body">Review your spending limits in Settings to continue.</p>
      <div className="budget-limit-actions">
        {onOpenBudgetSettings ? (
          <Button
            variant="solid"
            size="md"
            onClick={() => {
              onDismiss();
              onOpenBudgetSettings();
            }}
            testId="budget-limit-settings-btn"
          >
            Open Budget Settings
          </Button>
        ) : null}
        <Button variant="line" size="md" onClick={onDismiss} testId="budget-limit-dismiss-btn">
          Not now
        </Button>
      </div>
    </section>
  );
}
