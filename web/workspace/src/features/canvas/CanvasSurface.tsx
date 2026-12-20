import type { AuraWorkspaceClient } from '../../api/client';
import type { CanvasInteractResponse, CanvasPanel } from '../../api/types';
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

export function CanvasSurface({
  client,
  panels,
  activeSessionId,
  onPanelUpdated,
  onPanelDismissed,
  onUnlockRequired,
}: CanvasSurfaceProps) {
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

          {panel.schema_version === 'a2ui.v1' && panel.blueprint ? (
            <A2UIRenderer panel={panel} blueprint={panel.blueprint} onInteract={handleInteract} />
          ) : panel.schema_version === 'mcp_app.v1' && panel.mcp_app ? (
            <MCPAppFrame panel={panel} mcpApp={panel.mcp_app} onInteract={handleInteract} />
          ) : (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
              {(panel.components || []).map((comp, idx) => {
                if (comp.type === 'text' && typeof comp.markdown === 'string') {
                  return <MarkdownRenderer key={idx} content={comp.markdown} />;
                }
                if (comp.type === 'callout') {
                  return (
                    <div key={idx} className="banner">
                      <span>{String(comp.body || '')}</span>
                    </div>
                  );
                }
                if (comp.type === 'metric_row' && Array.isArray(comp.items)) {
                  return (
                    <div key={idx} className="grid-3">
                      {(comp.items as Array<{ label: string; value: string }>).map((m) => (
                        <div key={m.label} className="card card-compact">
                          <span className="field-hint">{m.label}</span>
                          <strong className="mono">{m.value}</strong>
                        </div>
                      ))}
                    </div>
                  );
                }
                return null;
              })}
            </div>
          )}
        </article>
      ))}
    </div>
  );
}
