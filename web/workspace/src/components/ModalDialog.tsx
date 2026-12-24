import { useEffect, useRef, type CSSProperties, type ReactNode } from 'react';

const FOCUSABLE =
  'a[href], button:not([disabled]), input:not([disabled]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])';

const INITIAL_FOCUS = '[data-autofocus], input:not([disabled]), select:not([disabled]), textarea:not([disabled])';

const openDialogs: symbol[] = [];

interface ModalDialogProps {
  label?: string;
  labelledBy?: string;
  testId?: string;
  style?: CSSProperties;
  onDismiss: () => void;
  children: ReactNode;
}

export function ModalDialog({ label, labelledBy, testId, style, onDismiss, children }: ModalDialogProps) {
  const panelRef = useRef<HTMLDivElement>(null);
  const dismissRef = useRef(onDismiss);
  dismissRef.current = onDismiss;

  useEffect(() => {
    const panel = panelRef.current;
    if (!panel) return;
    const id = Symbol('dialog');
    openDialogs.push(id);
    const previous = document.activeElement as HTMLElement | null;
    (panel.querySelector<HTMLElement>(INITIAL_FOCUS) ?? panel).focus();

    const handleKeyDown = (event: KeyboardEvent) => {
      if (openDialogs[openDialogs.length - 1] !== id) return;
      if (event.key === 'Escape') {
        event.preventDefault();
        dismissRef.current();
        return;
      }
      if (event.key !== 'Tab') return;
      const items = Array.from(panel.querySelectorAll<HTMLElement>(FOCUSABLE));
      const first = items[0];
      const last = items[items.length - 1];
      const active = document.activeElement;
      const outside = !panel.contains(active);
      if (event.shiftKey && (outside || active === first || active === panel)) {
        event.preventDefault();
        last?.focus();
      } else if (!event.shiftKey && (outside || active === last)) {
        event.preventDefault();
        first?.focus();
      }
    };

    document.addEventListener('keydown', handleKeyDown);
    return () => {
      document.removeEventListener('keydown', handleKeyDown);
      openDialogs.splice(openDialogs.indexOf(id), 1);
      previous?.focus();
    };
  }, []);

  return (
    <div
      className="modal-backdrop"
      role="dialog"
      aria-modal="true"
      aria-label={label}
      aria-labelledby={labelledBy}
      data-testid={testId}
    >
      <div className="modal-panel" style={style} ref={panelRef} tabIndex={-1}>
        {children}
      </div>
    </div>
  );
}
