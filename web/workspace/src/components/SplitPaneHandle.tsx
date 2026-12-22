import { useCallback, useRef, useState } from 'react';

export interface SplitPaneHandleProps {
  side: 'left' | 'right';
  label: string;
  value: number;
  min: number;
  max: number;
  defaultValue: number;
  onChange: (nextWidth: number) => void;
  onCommit?: (finalWidth: number) => void;
  testId?: string;
}

const KEYBOARD_STEP = 16;

export function SplitPaneHandle({
  side,
  label,
  value,
  min,
  max,
  defaultValue,
  onChange,
  onCommit,
  testId,
}: SplitPaneHandleProps) {
  const [dragging, setDragging] = useState(false);
  const dragStateRef = useRef<{ startX: number; startWidth: number; pointerId: number } | null>(null);
  const latestValueRef = useRef(value);
  latestValueRef.current = value;

  const clamp = useCallback((w: number) => Math.round(Math.min(max, Math.max(min, w))), [min, max]);

  const handlePointerDown = (e: React.PointerEvent<HTMLDivElement>) => {
    if (e.button !== 0) return;
    e.preventDefault();
    dragStateRef.current = { startX: e.clientX, startWidth: value, pointerId: e.pointerId };
    setDragging(true);
    if (typeof e.currentTarget.setPointerCapture === 'function') {
      try {
        e.currentTarget.setPointerCapture(e.pointerId);
      } catch {
        /* ignore synthetic pointer events in tests */
      }
    }
  };

  const handlePointerMove = (e: React.PointerEvent<HTMLDivElement>) => {
    const state = dragStateRef.current;
    if (!state || e.pointerId !== state.pointerId) return;
    const delta = e.clientX - state.startX;
    const raw = side === 'left' ? state.startWidth + delta : state.startWidth - delta;
    const next = clamp(raw);
    latestValueRef.current = next;
    onChange(next);
  };

  const finishDrag = (e: React.PointerEvent<HTMLDivElement>) => {
    const state = dragStateRef.current;
    if (!state || e.pointerId !== state.pointerId) return;
    dragStateRef.current = null;
    setDragging(false);
    if (typeof e.currentTarget.releasePointerCapture === 'function') {
      try {
        e.currentTarget.releasePointerCapture(state.pointerId);
      } catch {
        /* ignore */
      }
    }
    onCommit?.(latestValueRef.current);
  };

  const handleKeyDown = (e: React.KeyboardEvent<HTMLDivElement>) => {
    let next: number | null = null;
    if (e.key === 'ArrowRight') {
      next = clamp(side === 'left' ? value + KEYBOARD_STEP : value - KEYBOARD_STEP);
    } else if (e.key === 'ArrowLeft') {
      next = clamp(side === 'left' ? value - KEYBOARD_STEP : value + KEYBOARD_STEP);
    } else if (e.key === 'Home') {
      next = min;
    } else if (e.key === 'End') {
      next = max;
    } else if (e.key === 'Enter' || e.key === '0') {
      next = clamp(defaultValue);
    }
    if (next !== null) {
      e.preventDefault();
      latestValueRef.current = next;
      onChange(next);
      onCommit?.(next);
    }
  };

  const handleDoubleClick = () => {
    const reset = clamp(defaultValue);
    latestValueRef.current = reset;
    onChange(reset);
    onCommit?.(reset);
  };

  return (
    <div
      role="separator"
      aria-orientation="vertical"
      aria-label={label}
      aria-valuenow={Math.round(value)}
      aria-valuemin={min}
      aria-valuemax={max}
      tabIndex={0}
      title={`${label} (drag to resize, double-click to reset)`}
      data-testid={testId}
      className={`split-pane-handle split-pane-handle-${side} ${dragging ? 'dragging' : ''}`}
      onPointerDown={handlePointerDown}
      onPointerMove={handlePointerMove}
      onPointerUp={finishDrag}
      onPointerCancel={finishDrag}
      onKeyDown={handleKeyDown}
      onDoubleClick={handleDoubleClick}
    />
  );
}
