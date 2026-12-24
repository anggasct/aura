import { useCallback, useEffect, useState } from 'react';
import './overlay.css';

export const OVERLAY_DWELL_DELAY_MS = 500;
export const OVERLAY_STATE_EVENT = 'aura://astral-overlay-state';

export type OverlayAllowedAction = 'pause' | 'resume' | 'stop' | 'focus_approval';
export type OverlaySurfaceMode = 'all' | 'canvas' | 'pill';

export interface OverlayRect {
  x: number;
  y: number;
  width: number;
  height: number;
}

export interface OverlayCursorState {
  x: number;
  y: number;
  visible?: boolean;
  clicking: boolean;
}

export interface OverlayHighlight {
  rect: OverlayRect;
  label?: string;
}

export interface OverlayHudState {
  session_id: string;
  mode: 'guide' | 'copilot';
  visible?: boolean;
  paused?: boolean;
  cursor?: OverlayCursorState | null;
  highlights: OverlayHighlight[];
  banner_text: string;
  pending_approval_id?: string | null;
  pending_approval_summary?: string | null;
  pending_target_rect?: OverlayRect | null;
  physical_mouse_hook_supported?: boolean;
}

interface TauriOverlayInternals {
  invoke: <T>(cmd: string, args?: Record<string, unknown>) => Promise<T>;
  transformCallback?: (callback: (payload: unknown) => void, once?: boolean) => number;
}

interface TauriEventApi {
  listen?: <T>(event: string, handler: (event: { payload: T }) => void) => Promise<() => void>;
}

function getOverlayInternals(): TauriOverlayInternals | null {
  if (typeof window === 'undefined') return null;
  const win = window as unknown as { __TAURI_INTERNALS__?: TauriOverlayInternals };
  return win.__TAURI_INTERNALS__ || null;
}

function getOverlayEventApi(): TauriEventApi | null {
  if (typeof window === 'undefined') return null;
  const win = window as unknown as { __TAURI__?: { event?: TauriEventApi } };
  return win.__TAURI__?.event || null;
}

function resolveSurfaceMode(explicit?: OverlaySurfaceMode): OverlaySurfaceMode {
  if (explicit) return explicit;
  if (typeof window === 'undefined') return 'all';
  const param = new URLSearchParams(window.location.search).get('surface');
  if (param === 'canvas' || param === 'pill') return param;
  return 'all';
}

function usePrefersReducedMotion(): boolean {
  const [reduced, setReduced] = useState<boolean>(() => {
    if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') {
      return false;
    }
    return window.matchMedia('(prefers-reduced-motion: reduce)').matches;
  });

  useEffect(() => {
    if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') {
      return;
    }
    const mq = window.matchMedia('(prefers-reduced-motion: reduce)');
    const onChange = (event: MediaQueryListEvent) => setReduced(event.matches);
    setReduced(mq.matches);
    if (typeof mq.addEventListener === 'function') {
      mq.addEventListener('change', onChange);
      return () => mq.removeEventListener('change', onChange);
    }
    return undefined;
  }, []);

  return reduced;
}

interface AstralOverlayHudProps {
  initialState?: OverlayHudState | null;
  surface?: OverlaySurfaceMode;
  onActionInvoke?: (payload: {
    sessionId: string;
    action: OverlayAllowedAction;
    approvalId?: string;
  }) => Promise<void> | void;
}

export function AstralOverlayHud({
  initialState = null,
  surface,
  onActionInvoke,
}: AstralOverlayHudProps) {
  const activeSurface = resolveSurfaceMode(surface);
  const [hud, setHud] = useState<OverlayHudState | null>(initialState);
  const [controlsArmed, setControlsArmed] = useState(false);
  const [busyAction, setBusyAction] = useState<OverlayAllowedAction | null>(null);
  const [actionError, setActionError] = useState<string | null>(null);
  const reducedMotion = usePrefersReducedMotion();

  useEffect(() => {
    setHud(initialState);
  }, [initialState]);

  const isVisible = Boolean(hud && hud.visible !== false);

  const dwellKey =
    isVisible && hud
      ? `${hud.session_id}:${hud.mode}:${hud.pending_approval_id || ''}:${hud.banner_text ? '1' : '0'}`
      : '';

  useEffect(() => {
    if (!dwellKey) {
      setControlsArmed(false);
      return;
    }
    setControlsArmed(false);
    setActionError(null);
    const timer = window.setTimeout(() => {
      setControlsArmed(true);
    }, OVERLAY_DWELL_DELAY_MS);
    return () => window.clearTimeout(timer);
  }, [dwellKey]);

  useEffect(() => {
    let disposed = false;
    const unlisteners: Array<() => void> = [];

    const registerUnlisten = (fn: () => void) => {
      if (disposed) {
        fn();
      } else {
        unlisteners.push(fn);
      }
    };

    const applyPayload = (payload: OverlayHudState | null | undefined) => {
      if (disposed) return;
      if (!payload || !payload.session_id || payload.visible === false) {
        setHud(null);
        return;
      }
      setHud(payload);
    };

    const eventApi = getOverlayEventApi();
    const internals = getOverlayInternals();
    if (eventApi?.listen) {
      void eventApi
        .listen<OverlayHudState>(OVERLAY_STATE_EVENT, (evt) => applyPayload(evt.payload))
        .then(registerUnlisten)
        .catch(() => undefined);
    } else if (internals && typeof internals.transformCallback === 'function') {
      const handlerId = internals.transformCallback((evt) => {
        const wrapped = evt as { payload?: OverlayHudState };
        applyPayload(wrapped?.payload !== undefined ? wrapped.payload : (evt as OverlayHudState));
      }, false);
      void internals
        .invoke<number>('plugin:event|listen', {
          event: OVERLAY_STATE_EVENT,
          target: { kind: 'Any' },
          handler: handlerId,
        })
        .then((eventId) => {
          registerUnlisten(() => {
            void internals
              .invoke('plugin:event|unlisten', { event: OVERLAY_STATE_EVENT, eventId })
              .catch(() => undefined);
          });
        })
        .catch(() => undefined);
    }

    const onDomEvent = (evt: Event) => {
      applyPayload((evt as CustomEvent<OverlayHudState | null>).detail);
    };
    window.addEventListener(OVERLAY_STATE_EVENT, onDomEvent);
    unlisteners.push(() => window.removeEventListener(OVERLAY_STATE_EVENT, onDomEvent));

    return () => {
      disposed = true;
      for (const unlisten of unlisteners) {
        unlisten();
      }
    };
  }, []);

  const dispatchAction = useCallback(
    async (action: OverlayAllowedAction, approvalId?: string) => {
      if (!hud || !controlsArmed || busyAction !== null) return;
      setBusyAction(action);
      setActionError(null);
      try {
        if (onActionInvoke) {
          await onActionInvoke({ sessionId: hud.session_id, action, approvalId });
          return;
        }
        const internals = getOverlayInternals();
        if (internals) {
          await internals.invoke('astral_overlay_action', {
            sessionId: hud.session_id,
            action,
            approvalId: approvalId ?? null,
          });
        }
      } catch (err) {
        setActionError(err instanceof Error ? err.message : 'Unable to send overlay action');
      } finally {
        setBusyAction(null);
      }
    },
    [busyAction, controlsArmed, hud, onActionInvoke],
  );

  if (!hud || !isVisible) {
    return null;
  }

  const showCanvas = activeSurface === 'all' || activeSurface === 'canvas';
  const showPill = activeSurface === 'all' || activeSurface === 'pill';
  const showCursor = Boolean(hud.mode === 'copilot' && hud.cursor && hud.cursor.visible !== false);
  const hasApproval = Boolean(hud.pending_approval_id);
  const expanded = hasApproval || hud.mode === 'copilot';
  const toggleAction: OverlayAllowedAction = hud.paused ? 'resume' : 'pause';

  return (
    <div
      className="astral-overlay-stage"
      data-testid="astral-overlay-stage"
      data-reduced-motion={reducedMotion ? 'true' : 'false'}
      data-mode={hud.mode}
      data-surface={activeSurface}
    >
      {showCanvas
        ? hud.highlights.map((item, idx) => (
            <div
              key={`${item.rect.x}-${item.rect.y}-${idx}`}
              className="astral-highlight-box"
              data-testid={`astral-highlight-${idx}`}
              style={{
                left: `${item.rect.x}px`,
                top: `${item.rect.y}px`,
                width: `${item.rect.width}px`,
                height: `${item.rect.height}px`,
              }}
            >
              {item.label ? <span className="astral-highlight-label">{item.label}</span> : null}
            </div>
          ))
        : null}

      {showCanvas && hud.pending_target_rect ? (
        <div
          className="astral-highlight-box astral-highlight-box--approval"
          data-testid="astral-approval-target-rect"
          style={{
            left: `${hud.pending_target_rect.x}px`,
            top: `${hud.pending_target_rect.y}px`,
            width: `${hud.pending_target_rect.width}px`,
            height: `${hud.pending_target_rect.height}px`,
          }}
        >
          <span className="astral-highlight-label">Pending Approval Target</span>
        </div>
      ) : null}

      {showCanvas && showCursor && hud.cursor ? (
        <div
          className={`astral-virtual-cursor${hud.cursor.clicking ? ' astral-virtual-cursor--clicking' : ''}`}
          data-testid="astral-virtual-cursor"
          data-clicking={hud.cursor.clicking ? 'true' : 'false'}
          style={{
            transform: `translate3d(${hud.cursor.x}px, ${hud.cursor.y}px, 0)`,
          }}
          aria-hidden="true"
        >
          <svg viewBox="0 0 24 24" width="22" height="22" fill="none">
            <path
              d="M4 3L19 11.5L12.5 13.5L10 20L4 3Z"
              fill="#22d3ee"
              stroke="#0f172a"
              strokeWidth="1.6"
              strokeLinejoin="round"
            />
          </svg>
        </div>
      ) : null}

      {showPill ? (
        <div
          className={`astral-status-pill${expanded ? ' astral-status-pill--expanded' : ''}`}
          role="status"
          aria-live="polite"
          data-testid="astral-status-pill"
          data-pill-height={expanded ? '48' : '32'}
          data-controls-armed={controlsArmed ? 'true' : 'false'}
        >
          <span
            className={`astral-pill-dot${hud.paused ? ' astral-pill-dot--paused' : ''}`}
            aria-hidden="true"
          />
          <div className="astral-pill-text">
            <span>
              {hud.banner_text ||
                (hud.mode === 'copilot' ? 'Aura Co-Pilot active' : 'Aura Guide active')}
            </span>
            {hasApproval && hud.pending_approval_summary ? (
              <span className="astral-pill-sub" data-testid="astral-approval-summary">
                {hud.pending_approval_summary}
              </span>
            ) : null}
            {hud.physical_mouse_hook_supported === false ? (
              <span className="astral-pill-sub" data-testid="astral-wayland-disclosure">
                Press Ctrl+Alt+Esc to stop
              </span>
            ) : null}
            {actionError ? (
              <span className="astral-pill-error" role="alert" data-testid="astral-pill-error">
                {actionError}
              </span>
            ) : null}
          </div>

          <div className="astral-pill-actions">
            {hasApproval && hud.pending_approval_id ? (
              <button
                type="button"
                className="astral-pill-btn astral-pill-btn--primary"
                disabled={!controlsArmed || busyAction !== null}
                onClick={() =>
                  void dispatchAction('focus_approval', hud.pending_approval_id || undefined)
                }
              >
                Review &amp; Approve
              </button>
            ) : null}
            <button
              type="button"
              className="astral-pill-btn"
              disabled={!controlsArmed || busyAction !== null}
              onClick={() => void dispatchAction(toggleAction)}
            >
              {hud.paused ? 'Resume' : 'Pause'}
            </button>
            <button
              type="button"
              className="astral-pill-btn astral-pill-btn--danger"
              disabled={!controlsArmed || busyAction !== null}
              onClick={() => void dispatchAction('stop')}
            >
              Stop
            </button>
          </div>
        </div>
      ) : null}
    </div>
  );
}
