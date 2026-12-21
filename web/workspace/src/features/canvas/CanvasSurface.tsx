import { useState } from 'react';
import type { AuraWorkspaceClient } from '../../api/client';
import type {
  CanvasActionButton,
  CanvasActionInput,
  CanvasComponent,
  CanvasInteractResponse,
  CanvasPanel,
  CanvasTone,
} from '../../api/types';
import { AlertTriangleIcon, LayoutIcon, TrashIcon } from '../../components/Icons';
import { MarkdownRenderer } from '../../components/MarkdownRenderer';
import { A2UIRenderer } from './A2UIRenderer';
import { MCPAppFrame } from './MCPAppFrame';

interface CanvasSurfaceProps {
  client: AuraWorkspaceClient;
  panels: CanvasPanel[];
  activeSessionId?: string;
  onPanelUpdated: (panel: CanvasPanel) => void;
  onPanelDismissed: (panelId: string) => void;
  onUnlockRequired: (res: CanvasInteractResponse) => void;
}

function toneBadgeClass(tone?: CanvasTone): string {
  switch (tone) {
    case 'ok':
      return 'badge badge-success';
    case 'warn':
      return 'badge badge-warn';
    case 'danger':
      return 'badge badge-danger';
    default:
      return 'badge';
  }
}

function toneTextColor(tone?: CanvasTone): string | undefined {
  switch (tone) {
    case 'ok':
      return 'var(--success-ink)';
    case 'warn':
      return 'var(--warn-ink)';
    case 'danger':
      return 'var(--danger-ink)';
    default:
      return undefined;
  }
}

function toneProgressFill(tone?: CanvasTone): string {
  switch (tone) {
    case 'ok':
      return 'var(--success-ink)';
    case 'warn':
      return 'var(--warn-ink)';
    case 'danger':
      return 'var(--danger-solid)';
    default:
      return 'var(--accent-bg)';
  }
}

function resolveSafeHttpUrl(raw?: string): string | null {
  const trimmed = (raw || '').trim();
  if (!trimmed) {
    return null;
  }
  try {
    const parsed = new URL(trimmed);
    if ((parsed.protocol === 'http:' || parsed.protocol === 'https:') && parsed.host.length > 0) {
      return parsed.toString();
    }
    return null;
  } catch {
    return null;
  }
}

function resolveProgressPercent(comp: Extract<CanvasComponent, { type: 'progress' }>): number | null {
  if (typeof comp.percent === 'number' && Number.isFinite(comp.percent)) {
    return Math.max(0, Math.min(100, Math.round(comp.percent)));
  }
  if (
    typeof comp.current === 'number' &&
    typeof comp.total === 'number' &&
    Number.isFinite(comp.current) &&
    Number.isFinite(comp.total) &&
    comp.total > 0
  ) {
    return Math.max(0, Math.min(100, Math.round((comp.current / comp.total) * 100)));
  }
  return null;
}

function LegacyCanvasComponents({
  panel,
  busy,
  onAction,
}: {
  panel: CanvasPanel;
  busy: boolean;
  onAction: (panel: CanvasPanel, input: CanvasActionInput) => Promise<void>;
}) {
  const components = panel.components || [];

  const renderButtonClass = (style?: CanvasActionButton['style']) =>
    `btn btn-sm ${style === 'primary' ? 'btn-primary' : style === 'danger' ? 'btn-danger' : ''}`.trim();

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }} data-testid={`legacy-panel-${panel.id}`}>
      {components.map((comp, idx) => {
        switch (comp.type) {
          case 'text':
            return <MarkdownRenderer key={idx} content={comp.markdown || ''} />;

          case 'callout': {
            const bannerClass =
              comp.tone === 'ok'
                ? 'banner banner-success'
                : comp.tone === 'danger'
                  ? 'banner banner-danger'
                  : comp.tone === 'warn'
                    ? 'banner'
                    : 'card card-compact';
            return (
              <div key={idx} className={bannerClass} data-tone={comp.tone || 'neutral'}>
                <div style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
                  {comp.title && <strong style={{ fontSize: 13.5 }}>{comp.title}</strong>}
                  <span>{comp.body || ''}</span>
                </div>
              </div>
            );
          }

          case 'metric_row':
            return (
              <div key={idx} className="grid-3">
                {(comp.items || []).map((m, mIdx) => (
                  <div key={`${m.label}-${mIdx}`} className="card card-compact" style={{ gap: 4 }}>
                    <span className="field-hint">{m.label}</span>
                    <strong className="mono" style={{ fontSize: 16 }}>
                      {m.value}
                    </strong>
                    {m.delta && <span className={`${toneBadgeClass(m.tone)} mono`}>{m.delta}</span>}
                  </div>
                ))}
              </div>
            );

          case 'progress': {
            const indeterminate = Boolean(comp.indeterminate);
            const pct = indeterminate ? null : resolveProgressPercent(comp);
            const readout = indeterminate
              ? 'Running'
              : comp.current !== undefined && comp.total !== undefined && comp.total > 0 && pct !== null
                ? `${comp.current}/${comp.total} · ${pct}%`
                : pct !== null
                  ? `${pct}%`
                  : '';
            return (
              <div key={idx} style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
                <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 8 }}>
                  <span style={{ fontWeight: 600, fontSize: 13 }}>{comp.label}</span>
                  {readout && <span className="field-hint mono">{readout}</span>}
                </div>
                <div
                  className="update-progress-track"
                  role="progressbar"
                  aria-label={comp.label}
                  aria-valuemin={0}
                  aria-valuemax={100}
                  aria-valuenow={indeterminate ? undefined : (pct ?? 0)}
                >
                  <div
                    className={`update-progress-fill${indeterminate ? ' indeterminate' : ''}`}
                    style={
                      indeterminate
                        ? undefined
                        : {
                            width: `${pct ?? 0}%`,
                            background: toneProgressFill(comp.tone),
                          }
                    }
                  />
                </div>
                {comp.detail && <span className="field-hint">{comp.detail}</span>}
              </div>
            );
          }

          case 'checklist': {
            const items = comp.items || [];
            const doneCount = items.filter((item) => item.checked).length;
            const interactive = Boolean(comp.interactive);
            return (
              <div key={idx} style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
                <div style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'center', gap: 8 }}>
                  <strong style={{ fontSize: 13 }}>{comp.title || 'Checklist'}</strong>
                  <span className="field-hint mono">
                    {doneCount}/{items.length}
                  </span>
                </div>
                <div className="card card-compact" style={{ gap: 8 }}>
                  {items.map((item) => {
                    const itemInputId = `canvas-chk-${panel.id}-${comp.id}-${item.id}`;
                    const isRunning = !item.checked && item.status === 'running';
                    const isBlocked = !item.checked && item.status === 'blocked';
                    return (
                      <div
                        key={item.id}
                        style={{ display: 'flex', alignItems: 'flex-start', justifyContent: 'space-between', gap: 10 }}
                      >
                        <label
                          htmlFor={itemInputId}
                          style={{
                            display: 'flex',
                            alignItems: 'flex-start',
                            gap: 8,
                            cursor: interactive && !busy ? 'pointer' : 'default',
                            flex: 1,
                          }}
                        >
                          <input
                            id={itemInputId}
                            type="checkbox"
                            checked={Boolean(item.checked)}
                            disabled={!interactive || busy}
                            onChange={() => {
                              if (!interactive || busy) return;
                              void onAction(panel, {
                                action_type: 'toggle_checklist',
                                checklist_id: comp.id,
                                item_id: item.id,
                                checked: !item.checked,
                              });
                            }}
                          />
                          <span style={{ display: 'flex', flexDirection: 'column', gap: 2 }}>
                            <span
                              style={{
                                textDecoration: item.checked ? 'line-through' : undefined,
                                color: item.checked ? 'var(--ink-muted)' : 'var(--ink-primary)',
                              }}
                            >
                              {item.label}
                            </span>
                            {item.detail && <span className="field-hint">{item.detail}</span>}
                          </span>
                        </label>
                        {isRunning && <span className="badge badge-success">Running</span>}
                        {isBlocked && <span className="badge badge-danger">Blocked</span>}
                      </div>
                    );
                  })}
                </div>
              </div>
            );
          }

          case 'key_value':
            return (
              <dl
                key={idx}
                className="card card-compact"
                style={{ margin: 0, display: 'flex', flexDirection: 'column', gap: 8 }}
              >
                {(comp.rows || []).map((row, rIdx) => (
                  <div
                    key={`${row.key}-${rIdx}`}
                    style={{ display: 'flex', justifyContent: 'space-between', alignItems: 'baseline', gap: 12 }}
                  >
                    <dt className="field-hint" style={{ margin: 0 }}>
                      {row.key}
                    </dt>
                    <dd
                      className={row.mono ? 'mono' : undefined}
                      style={{
                        margin: 0,
                        fontWeight: 600,
                        fontSize: 13.5,
                        color: toneTextColor(row.tone) || 'var(--ink-primary)',
                        textAlign: 'right',
                      }}
                    >
                      {row.value}
                    </dd>
                  </div>
                ))}
              </dl>
            );

          case 'table':
            return (
              <div key={idx} className="table-wrap">
                <table className="table">
                  {comp.caption && (
                    <caption style={{ textAlign: 'left', padding: 8, fontWeight: 600 }}>{comp.caption}</caption>
                  )}
                  <thead>
                    <tr>
                      {(comp.headers || []).map((header, hIdx) => (
                        <th key={`${header}-${hIdx}`}>{header}</th>
                      ))}
                    </tr>
                  </thead>
                  <tbody>
                    {(comp.rows || []).map((row, rIdx) => (
                      <tr key={rIdx}>
                        {row.map((cell, cIdx) => (
                          <td key={cIdx}>{cell}</td>
                        ))}
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
            );

          case 'divider':
            return (
              <hr
                key={idx}
                style={{
                  border: 'none',
                  borderTop: '1px solid var(--border-subtle)',
                  margin: '2px 0',
                  width: '100%',
                }}
              />
            );

          case 'actions':
            return (
              <div key={idx} className="row-actions">
                {(comp.buttons || []).map((btn) => {
                  if (btn.action_type === 'open_url') {
                    const safeUrl = resolveSafeHttpUrl(btn.url);
                    if (!safeUrl) {
                      return (
                        <button key={btn.id} type="button" className={renderButtonClass(btn.style)} disabled>
                          {btn.label}
                        </button>
                      );
                    }
                    return (
                      <a
                        key={btn.id}
                        href={safeUrl}
                        target="_blank"
                        rel="noopener noreferrer"
                        className={renderButtonClass(btn.style)}
                        style={{ textDecoration: 'none' }}
                      >
                        {btn.label}
                      </a>
                    );
                  }
                  if (btn.action_type === 'dismiss') {
                    return (
                      <button
                        key={btn.id}
                        type="button"
                        className={renderButtonClass(btn.style)}
                        disabled={busy}
                        onClick={() => void onAction(panel, { action_type: 'dismiss' })}
                      >
                        {btn.label}
                      </button>
                    );
                  }
                  return (
                    <button
                      key={btn.id}
                      type="button"
                      className={renderButtonClass(btn.style)}
                      disabled={busy}
                      onClick={() =>
                        void onAction(panel, {
                          action_type: 'prompt',
                          button_id: btn.id,
                        })
                      }
                    >
                      {btn.label}
                    </button>
                  );
                })}
              </div>
            );

          default:
            return null;
        }
      })}
    </div>
  );
}

export function CanvasSurface({
  client,
  panels,
  activeSessionId,
  onPanelUpdated,
  onPanelDismissed,
  onUnlockRequired,
}: CanvasSurfaceProps) {
  const [busyPanels, setBusyPanels] = useState<Record<string, boolean>>({});
  const [panelErrors, setPanelErrors] = useState<Record<string, string>>({});

  const handleInteract = async (
    panel: CanvasPanel,
    actionId: string,
    payload: Record<string, unknown>,
    operationId?: string,
    bridgeNonce?: string,
  ): Promise<CanvasInteractResponse> => {
    const res = await client.interactCanvasPanel(panel.id, {
      panel_version: panel.version,
      action_id: actionId,
      payload,
      session_id: panel.session_id || activeSessionId,
      operation_id: operationId,
      bridge_nonce: bridgeNonce,
    });
    if (res.panel) {
      onPanelUpdated(res.panel);
    }
    if (res.unlock_required) {
      onUnlockRequired(res);
    }
    return res;
  };

  const handleLegacyAction = async (panel: CanvasPanel, input: CanvasActionInput): Promise<void> => {
    setBusyPanels((prev) => ({ ...prev, [panel.id]: true }));
    setPanelErrors((prev) => {
      if (!(panel.id in prev)) return prev;
      const next = { ...prev };
      delete next[panel.id];
      return next;
    });
    try {
      const res = await client.actionCanvasPanel(panel.id, {
        ...input,
        session_id: input.session_id || panel.session_id || activeSessionId,
      });
      if (input.action_type === 'dismiss') {
        onPanelDismissed(panel.id);
      } else if (res.panel) {
        onPanelUpdated(res.panel);
      }
    } catch (err) {
      setPanelErrors((prev) => ({
        ...prev,
        [panel.id]: err instanceof Error ? err.message : 'Canvas action failed.',
      }));
    } finally {
      setBusyPanels((prev) => ({ ...prev, [panel.id]: false }));
    }
  };

  const handleDismiss = async (panelId: string) => {
    await client.dismissCanvasPanel(panelId);
    onPanelDismissed(panelId);
  };

  if (panels.length === 0) {
    return (
      <div className="card card-compact" data-testid="canvas-empty">
        <div className="row-actions">
          <LayoutIcon size={16} />
          <strong>Interactive Canvas</strong>
        </div>
        <p className="card-subtitle">
          Agent-generated A2UI dashboards, forms, charts, and sandboxed MCP Apps appear here with strict chrome
          isolation.
        </p>
      </div>
    );
  }

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }} data-testid="canvas-surface">
      {panels.map((panel) => (
        <article key={panel.id} className="agent-panel-shell" data-testid={`agent-panel-${panel.id}`}>
          <div className="card-header">
            <div style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
              <div className="row-actions">
                <span className="agent-panel-badge" data-testid="agent-panel-badge">
                  <LayoutIcon size={12} />
                  <span>Agent Panel</span>
                </span>
                <span className="badge mono">{panel.schema_version}</span>
                <span className="badge mono">v{panel.version}</span>
                {panel.tainted && (
                  <span className="badge badge-danger">
                    <AlertTriangleIcon size={11} /> Tainted
                  </span>
                )}
              </div>
              <h2 className="card-title" style={{ fontSize: 15.5 }}>
                {panel.title}
              </h2>
              {panel.subtitle && <p className="card-subtitle">{panel.subtitle}</p>}
            </div>
            <button
              type="button"
              className="btn btn-ghost btn-icon"
              aria-label={`Dismiss panel ${panel.title}`}
              onClick={() => void handleDismiss(panel.id)}
            >
              <TrashIcon size={15} />
            </button>
          </div>

          {panelErrors[panel.id] && (
            <div className="banner banner-danger" role="alert">
              <span>{panelErrors[panel.id]}</span>
            </div>
          )}

          {panel.schema_version === 'a2ui.v1' && panel.blueprint ? (
            <A2UIRenderer panel={panel} blueprint={panel.blueprint} onInteract={handleInteract} />
          ) : panel.schema_version === 'mcp_app.v1' && panel.mcp_app ? (
            <MCPAppFrame panel={panel} mcpApp={panel.mcp_app} onInteract={handleInteract} />
          ) : (
            <LegacyCanvasComponents
              panel={panel}
              busy={Boolean(busyPanels[panel.id])}
              onAction={handleLegacyAction}
            />
          )}
        </article>
      ))}
    </div>
  );
}
