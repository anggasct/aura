import { useId, useRef, type KeyboardEvent } from 'react';

export interface ViewTabItem<T extends string = string> {
  id: T;
  label: string;
  count?: number;
  dot?: boolean;
  dotLabel?: string;
  disabled?: boolean;
}

export interface ViewTabsProps<T extends string = string> {
  tabs: readonly ViewTabItem<T>[];
  activeId: T;
  onChange: (id: T) => void;
  ariaLabel: string;
  panelIdPrefix?: string;
  className?: string;
  testId?: string;
}

export function ViewTabs<T extends string = string>({
  tabs,
  activeId,
  onChange,
  ariaLabel,
  panelIdPrefix,
  className,
  testId,
}: ViewTabsProps<T>) {
  const baseId = useId();
  const tabRefs = useRef<Array<HTMLButtonElement | null>>([]);
  const enabledIndices = tabs.reduce<number[]>((acc, tab, index) => {
    if (!tab.disabled) acc.push(index);
    return acc;
  }, []);
  const hasEnabledActive = tabs.some((tab) => tab.id === activeId && !tab.disabled);
  const fallbackFocusIndex = hasEnabledActive ? -1 : (enabledIndices[0] ?? -1);

  const focusAndSelect = (targetIndex: number) => {
    const target = tabs[targetIndex];
    if (!target || target.disabled) return;
    tabRefs.current[targetIndex]?.focus();
    onChange(target.id);
  };

  const handleKeyDown = (currentIndex: number, event: KeyboardEvent<HTMLButtonElement>) => {
    if (enabledIndices.length === 0) return;

    const currentPos = enabledIndices.indexOf(currentIndex);
    let nextIndex: number | undefined;

    if (event.key === 'ArrowRight') {
      const nextPos = currentPos === -1 ? 0 : (currentPos + 1) % enabledIndices.length;
      nextIndex = enabledIndices[nextPos];
    } else if (event.key === 'ArrowLeft') {
      const prevPos =
        currentPos === -1
          ? enabledIndices.length - 1
          : (currentPos - 1 + enabledIndices.length) % enabledIndices.length;
      nextIndex = enabledIndices[prevPos];
    } else if (event.key === 'Home') {
      nextIndex = enabledIndices[0];
    } else if (event.key === 'End') {
      nextIndex = enabledIndices[enabledIndices.length - 1];
    }

    if (nextIndex === undefined) return;
    event.preventDefault();
    focusAndSelect(nextIndex);
  };

  const containerClasses = ['ui-tabs', className ?? ''].filter(Boolean).join(' ');

  return (
    <div
      role="tablist"
      aria-label={ariaLabel}
      aria-orientation="horizontal"
      className={containerClasses}
      data-testid={testId}
    >
      {tabs.map((tab, index) => {
        const isSelected = tab.id === activeId;
        const isTabbable = (isSelected && !tab.disabled) || index === fallbackFocusIndex;
        return (
          <button
            key={tab.id}
            ref={(el) => {
              tabRefs.current[index] = el;
            }}
            id={`${baseId}-tab-${tab.id}`}
            type="button"
            role="tab"
            className="ui-tabs-trigger"
            aria-selected={isSelected}
            aria-controls={panelIdPrefix ? `${panelIdPrefix}-${tab.id}` : undefined}
            tabIndex={isTabbable ? 0 : -1}
            disabled={tab.disabled}
            onClick={() => {
              if (!tab.disabled) onChange(tab.id);
            }}
            onKeyDown={(event) => handleKeyDown(index, event)}
          >
            <span>{tab.label}</span>
            {tab.count !== undefined ? <span className="ui-tabs-count">{tab.count}</span> : null}
            {tab.count === undefined && tab.dot ? (
              <span
                className="ui-tabs-dot"
                aria-label={tab.dotLabel || 'Unread updates'}
                data-testid={`tab-dot-${tab.id}`}
              />
            ) : null}
          </button>
        );
      })}
    </div>
  );
}
