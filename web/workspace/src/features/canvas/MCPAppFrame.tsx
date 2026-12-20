import { useEffect, useMemo, useRef, useState } from 'react';
import type { CanvasInteractResponse, CanvasPanel, MCPAppDescriptor } from '../../api/types';

interface MCPAppFrameProps {
  panel: CanvasPanel;
  mcpApp: MCPAppDescriptor;
  onInteract: (
    panel: CanvasPanel,
    actionId: string,
    payload: Record<string, unknown>,
    operationId?: string,
    bridgeNonce?: string,
  ) => Promise<CanvasInteractResponse>;
}

function buildSandboxedSrcDoc(mcpApp: MCPAppDescriptor): string {
  const effectiveCsp = (mcpApp.csp || '').trim() || "default-src 'none'";
  const cspMeta = `<meta http-equiv="Content-Security-Policy" content="${effectiveCsp.replace(/"/g, '&quot;')}">`;
  if (mcpApp.html.toLowerCase().includes('<head>')) {
    return mcpApp.html.replace(/<head>/i, `<head>${cspMeta}`);
  }
  return `<!doctype html><html><head><meta charset="utf-8">${cspMeta}</head><body>${mcpApp.html}</body></html>`;
}

export function MCPAppFrame({ panel, mcpApp, onInteract }: MCPAppFrameProps) {
  const iframeRef = useRef<HTMLIFrameElement | null>(null);
  const [bridgeWarning, setBridgeWarning] = useState<string | null>(null);

  const srcDoc = useMemo(() => buildSandboxedSrcDoc(mcpApp), [mcpApp]);

  useEffect(() => {
    const onMessage = (event: MessageEvent) => {
      if (!iframeRef.current || event.source !== iframeRef.current.contentWindow) {
        return;
      }
      const data = event.data as {
        type?: string;
        bridge_nonce?: string;
        action_id?: string;
        payload?: Record<string, unknown>;
        operation_id?: string;
      } | null;
      if (!data || typeof data !== 'object' || data.type !== 'aura.mcp_app.interact') {
        return;
      }
      if (!data.bridge_nonce || data.bridge_nonce !== mcpApp.bridge_nonce) {
        setBridgeWarning('Blocked unauthenticated panel message (invalid bridge_nonce).');
        return;
      }
      if (!data.action_id) {
        return;
      }
      setBridgeWarning(null);
      void onInteract(panel, data.action_id, data.payload || {}, data.operation_id, mcpApp.bridge_nonce).catch((err) => {
        setBridgeWarning(err instanceof Error ? err.message : 'Panel interaction denied.');
      });
    };

    window.addEventListener('message', onMessage);
    return () => window.removeEventListener('message', onMessage);
  }, [panel, mcpApp.bridge_nonce, onInteract]);

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }} data-testid={`mcp-app-panel-${panel.id}`}>
      <div className="row-actions">
        <span className="badge mono">MCP: {mcpApp.server}</span>
        <span className="field-hint mono">{mcpApp.resource_uri}</span>
      </div>
      {bridgeWarning && (
        <div className="banner banner-danger" role="alert">
          <span>{bridgeWarning}</span>
        </div>
      )}
      <iframe
        ref={iframeRef}
        title={`Agent Panel: ${panel.title}`}
        className="mcp-iframe"
        sandbox="allow-scripts"
        referrerPolicy="no-referrer"
        srcDoc={srcDoc}
        data-testid={`mcp-app-iframe-${panel.id}`}
      />
    </div>
  );
}
