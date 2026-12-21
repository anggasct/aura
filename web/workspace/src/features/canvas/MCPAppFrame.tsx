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

function escapeHtmlAttr(raw: string): string {
  return raw
    .replace(/&/g, '&amp;')
    .replace(/"/g, '&quot;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;');
}

function escapeForInlineScript(raw: string): string {
  return raw
    .replace(/<\//g, '<\\/')
    .replace(/<!--/g, '<\\!--')
    .replace(/\u2028/g, '\\u2028')
    .replace(/\u2029/g, '\\u2029');
}

export function buildMCPAppBootstrapScript(bridgeNonce: string, allowedActions?: string[]): string {
  const cleanNonce = bridgeNonce.trim();
  const cleanActions = (allowedActions || []).filter((item) => typeof item === 'string' && item.trim().length > 0);
  const nonceJson = JSON.stringify(cleanNonce);
  const actionsJson = JSON.stringify(cleanActions);
  const raw =
    `(function(){if(window.__AURA_MCP_BRIDGE__)return;` +
    `var n=${nonceJson};var a=${actionsJson};` +
    `var b=Object.freeze({version:1,bridge_nonce:n,bridgeNonce:n,allowed_actions:Object.freeze(a.slice()),allowedActions:Object.freeze(a.slice()),` +
    `postAction:function(id,p){var k=typeof id==="string"?id.trim():"";if(!k)return false;` +
    `var d=p&&typeof p==="object"&&!Array.isArray(p)?p:{};` +
    `if(window.AuraMCPBridge&&typeof window.AuraMCPBridge.postAction==="function"){window.AuraMCPBridge.postAction(n,k,JSON.stringify(d));return true;}` +
    `if(window.webkit&&window.webkit.messageHandlers&&window.webkit.messageHandlers.AuraMCPBridge&&typeof window.webkit.messageHandlers.AuraMCPBridge.postMessage==="function"){window.webkit.messageHandlers.AuraMCPBridge.postMessage({nonce:n,action_id:k,payload:JSON.stringify(d)});return true;}` +
    `if(window.parent&&window.parent!==window&&typeof window.parent.postMessage==="function"){window.parent.postMessage({type:"aura.mcp_app.interact",bridge_nonce:n,action_id:k,payload:d},"*");return true;}` +
    `return false;}});` +
    `Object.defineProperty(window,"__AURA_MCP_BRIDGE__",{value:b,writable:false,configurable:false,enumerable:false});})();`;
  return escapeForInlineScript(raw);
}

export function buildSandboxedSrcDoc(mcpApp: MCPAppDescriptor): string {
  const effectiveCsp = (mcpApp.csp || '').trim() || "default-src 'none'";
  const cspMeta = `<meta http-equiv="Content-Security-Policy" content="${escapeHtmlAttr(effectiveCsp)}">`;
  const cleanCspNonce = (mcpApp.csp_nonce || '').trim();
  const cleanBridgeNonce = (mcpApp.bridge_nonce || '').trim();
  const rawHtml = mcpApp.html || '';

  const hasInjectedBridge =
    cleanCspNonce.length > 0 && rawHtml.includes(`<script nonce="${cleanCspNonce}" data-aura-mcp-bridge="1">`);
  let bootstrapTag = '';
  if (!hasInjectedBridge && cleanBridgeNonce.length > 0) {
    const nonceAttr = cleanCspNonce.length > 0 ? ` nonce="${escapeHtmlAttr(cleanCspNonce)}"` : '';
    bootstrapTag = `<script${nonceAttr} data-aura-mcp-bridge="1">${buildMCPAppBootstrapScript(cleanBridgeNonce, mcpApp.allowed_actions)}</script>`;
  }

  const headInjection = `${cspMeta}${bootstrapTag}`;
  const headOpenMatch = /<head\b[^>]*>/i.exec(rawHtml);
  if (headOpenMatch) {
    const insertAt = headOpenMatch.index + headOpenMatch[0].length;
    return `${rawHtml.slice(0, insertAt)}${headInjection}${rawHtml.slice(insertAt)}`;
  }

  const htmlOpenMatch = /<html\b[^>]*>/i.exec(rawHtml);
  if (htmlOpenMatch) {
    const insertAt = htmlOpenMatch.index + htmlOpenMatch[0].length;
    return `${rawHtml.slice(0, insertAt)}<head><meta charset="utf-8">${headInjection}</head>${rawHtml.slice(insertAt)}`;
  }

  const doctypeMatch = /^\s*<!doctype\b[^>]*>/i.exec(rawHtml);
  if (doctypeMatch) {
    const insertAt = doctypeMatch.index + doctypeMatch[0].length;
    return `${rawHtml.slice(0, insertAt)}<head><meta charset="utf-8">${headInjection}</head>${rawHtml.slice(insertAt)}`;
  }

  return `<!doctype html><html><head><meta charset="utf-8">${headInjection}</head><body>${rawHtml}</body></html>`;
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
      if (event.origin !== 'null' && event.origin !== '') {
        setBridgeWarning('Blocked panel message from unexpected origin.');
        return;
      }
      const data = event.data as {
        type?: string;
        bridge_nonce?: string;
        action_id?: string;
        payload?: unknown;
        operation_id?: string;
      } | null;
      if (!data || typeof data !== 'object' || data.type !== 'aura.mcp_app.interact') {
        return;
      }
      const expectedNonce = (mcpApp.bridge_nonce || '').trim();
      const providedNonce = typeof data.bridge_nonce === 'string' ? data.bridge_nonce.trim() : '';
      if (!expectedNonce || !providedNonce || providedNonce !== expectedNonce) {
        setBridgeWarning('Blocked unauthenticated panel message (invalid bridge_nonce).');
        return;
      }
      const actionId = typeof data.action_id === 'string' ? data.action_id.trim() : '';
      if (!actionId) {
        return;
      }
      if (mcpApp.allowed_actions && mcpApp.allowed_actions.length > 0 && !mcpApp.allowed_actions.includes(actionId)) {
        setBridgeWarning(`Blocked undeclared panel action "${actionId}".`);
        return;
      }
      const payload =
        data.payload && typeof data.payload === 'object' && !Array.isArray(data.payload)
          ? (data.payload as Record<string, unknown>)
          : {};
      setBridgeWarning(null);
      void onInteract(panel, actionId, payload, data.operation_id, expectedNonce).catch((err) => {
        setBridgeWarning(err instanceof Error ? err.message : 'Panel interaction denied.');
      });
    };

    window.addEventListener('message', onMessage);
    return () => window.removeEventListener('message', onMessage);
  }, [panel, mcpApp.bridge_nonce, mcpApp.allowed_actions, onInteract]);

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
