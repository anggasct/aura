import { useEffect, useState } from 'react';
import type { AuraWorkspaceClient } from '../../api/client';
import type {
  InstalledMCPServerItem,
  InstalledPluginItem,
  PersonaSummary,
} from '../../api/types';
import { ShieldLockIcon, XIcon } from '../../components/Icons';
import {
  applySignedConfigPatch,
  buildPersonaMcpBindingPatch,
  buildPersonaPluginBindingPatch,
} from './pluginConfigHelpers';

export type PluginDetailsTarget =
  | { kind: 'plugin'; item: InstalledPluginItem }
  | { kind: 'mcp'; item: InstalledMCPServerItem };

interface PluginDetailsDrawerProps {
  client: AuraWorkspaceClient;
  target: PluginDetailsTarget | null;
  personas: PersonaSummary[];
  deviceId?: string;
  onClose: () => void;
  onConnectPlugin: (plugin: InstalledPluginItem) => void;
  onUpdated: (message: string) => Promise<void> | void;
}

export function PluginDetailsDrawer({
  client,
  target,
  personas,
  deviceId,
  onClose,
  onConnectPlugin,
  onUpdated,
}: PluginDetailsDrawerProps) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [enableForAuraOnApprove, setEnableForAuraOnApprove] = useState(true);

  useEffect(() => {
    setError(null);
    setEnableForAuraOnApprove(true);
  }, [target?.kind, target?.kind === 'plugin' ? target.item.id : target?.item.name]);

  if (!target) return null;

  const ownerPersonas = personas.filter((p) => (p.audience || 'owner') === 'owner');
  const displayPersonas =
    ownerPersonas.length > 0
      ? ownerPersonas
      : [{ id: 'main', name: 'Aura', is_default: true, is_builtin: true, enabled: true, show_in_chat: true }];

  const handleApprovePlugin = async (plugin: InstalledPluginItem) => {
    setError(null);
    setBusy(true);
    try {
      let digest = plugin.digest.trim();
      if (digest.length < 12) {
        const reviewed = await client.executeOperation('plugin.review', { input: { id: plugin.id } });
        const reviewData = (reviewed.data as Record<string, unknown> | undefined) || {};
        if (typeof reviewData.digest === 'string' && reviewData.digest.trim().length >= 12) {
          digest = reviewData.digest.trim();
        }
      }
      if (digest.length < 12) {
        throw new Error(`Could not verify integrity digest for ${plugin.name}.`);
      }
      await client.executeUnlockedOperation('plugin.approve', { id: plugin.id, digest }, { deviceId });
      if (enableForAuraOnApprove) {
        const doc = await client.getConfig();
        const patch = buildPersonaPluginBindingPatch(doc, ['main'], plugin.id, true);
        await applySignedConfigPatch(client, patch, `Enable plugin ${plugin.id} for Aura`, doc);
      }
      await onUpdated(
        enableForAuraOnApprove
          ? `Approved ${plugin.name} and enabled it for Aura.`
          : `Approved ${plugin.name}.`,
      );
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to approve plugin.');
    } finally {
      setBusy(false);
    }
  };

  const handleTogglePersonaPlugin = async (plugin: InstalledPluginItem, personaId: string, enable: boolean) => {
    setError(null);
    setBusy(true);
    try {
      const doc = await client.getConfig();
      const patch = buildPersonaPluginBindingPatch(doc, [personaId], plugin.id, enable);
      await applySignedConfigPatch(
        client,
        patch,
        `${enable ? 'Enable' : 'Disable'} plugin ${plugin.id} for ${personaId}`,
        doc,
      );
      await onUpdated(
        `${enable ? 'Enabled' : 'Disabled'} ${plugin.name} for ${displayPersonas.find((p) => p.id === personaId)?.name || personaId}.`,
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to update persona binding.');
    } finally {
      setBusy(false);
    }
  };

  const handleTogglePersonaMcp = async (srv: InstalledMCPServerItem, personaId: string, enable: boolean) => {
    setError(null);
    setBusy(true);
    try {
      const doc = await client.getConfig();
      const patch = buildPersonaMcpBindingPatch(doc, [personaId], srv.entry, enable, personas);
      await applySignedConfigPatch(
        client,
        patch,
        `${enable ? 'Enable' : 'Disable'} MCP server ${srv.name} for ${personaId}`,
        doc,
      );
      await onUpdated(
        `${enable ? 'Enabled' : 'Disabled'} ${srv.name} for ${displayPersonas.find((p) => p.id === personaId)?.name || personaId}.`,
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to update persona MCP binding.');
    } finally {
      setBusy(false);
    }
  };

  const handlePluginOp = async (opId: string, input: Record<string, unknown>, successMsg: string, unlocked = false) => {
    setError(null);
    setBusy(true);
    try {
      if (unlocked) {
        await client.executeUnlockedOperation(opId, input, { deviceId });
      } else {
        await client.executeOperation(opId, { input });
      }
      await onUpdated(successMsg);
      if (opId === 'plugin.remove') {
        onClose();
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Operation failed.');
    } finally {
      setBusy(false);
    }
  };

  return (
    <div
      className="modal-backdrop"
      role="dialog"
      aria-modal="true"
      aria-label={target.kind === 'plugin' ? `${target.item.name} Details` : `${target.item.name} MCP Details`}
      data-testid="plugin-details-drawer"
    >
      <div className="modal-card" style={{ maxWidth: 620, maxHeight: '86vh', overflowY: 'auto' }}>
        <div className="modal-header">
          <div>
            <h3 className="modal-title" style={{ marginBottom: 2 }}>
              {target.item.name}
            </h3>
            <span className="field-hint">
              {target.kind === 'plugin'
                ? `Connector Plugin${target.item.version ? ` · v${target.item.version}` : ''}`
                : `MCP Server · ${target.item.transport}`}
            </span>
          </div>
          <button type="button" className="btn btn-ghost btn-icon" aria-label="Close details" onClick={onClose}>
            <XIcon size={15} />
          </button>
        </div>

        <div className="modal-body" style={{ display: 'flex', flexDirection: 'column', gap: 16 }}>
          {error && (
            <div className="banner banner-danger" role="alert">
              <span>{error}</span>
            </div>
          )}

          {target.kind === 'plugin' ? (
            <>
              {target.item.description && <p style={{ margin: 0, fontSize: 13.5 }}>{target.item.description}</p>}

              {target.item.pending_approval && (
                <div className="card card-compact" style={{ borderColor: 'var(--warn)', display: 'flex', flexDirection: 'column', gap: 10 }} data-testid="plugin-review-approve-card">
                  <div className="row-actions" style={{ gap: 8 }}>
                    <ShieldLockIcon size={16} />
                    <strong>Review &amp; Approve</strong>
                  </div>
                  <p className="field-hint" style={{ margin: 0 }}>
                    Inspect the declared tools and network egress hosts below. Approving activates this signed plugin on your Aura station.
                  </p>
                  <label className="row-actions" style={{ gap: 8, cursor: 'pointer', fontSize: 13 }}>
                    <input
                      type="checkbox"
                      checked={enableForAuraOnApprove}
                      data-testid="approve-enable-for-aura-checkbox"
                      onChange={(e) => setEnableForAuraOnApprove(e.target.checked)}
                    />
                    <span>Enable for Aura (default assistant)</span>
                  </label>
                  <div className="row-actions" style={{ justifyContent: 'flex-end', gap: 8 }}>
                    <button
                      type="button"
                      className="btn btn-primary btn-sm"
                      disabled={busy}
                      data-testid="drawer-approve-plugin-btn"
                      onClick={() => void handleApprovePlugin(target.item)}
                    >
                      {busy ? 'Approving…' : 'Approve & Activate'}
                    </button>
                  </div>
                </div>
              )}

              <div>
                <div className="field-label" style={{ marginBottom: 6 }}>Account &amp; Authorization</div>
                <div className="row-actions" style={{ justifyContent: 'space-between', flexWrap: 'wrap', gap: 8 }}>
                  <span className={`badge ${target.item.auth_status === 'connected' ? 'badge-success' : target.item.auth_status === 'none' ? '' : 'badge-warn'}`}>
                    {target.item.auth_status === 'connected'
                      ? 'Connected'
                      : target.item.auth_status === 'needs_login'
                        ? 'Needs Sign-In'
                        : target.item.auth_status === 'needs_credentials'
                          ? 'Needs Credentials'
                          : target.item.auth_status === 'none'
                            ? 'No Account Required'
                            : 'Authorization Error'}
                  </span>
                  {target.item.auth_kind !== 'none' && (
                    <div className="row-actions" style={{ gap: 8 }}>
                      <button
                        type="button"
                        className="btn btn-primary btn-sm"
                        disabled={busy || target.item.pending_approval || !target.item.enabled}
                        data-testid="drawer-connect-btn"
                        onClick={() => onConnectPlugin(target.item)}
                      >
                        {target.item.auth_status === 'connected' ? 'Reconnect' : 'Connect'}
                      </button>
                      {target.item.auth_status === 'connected' && target.item.auth_kind === 'oauth2' && (
                        <button
                          type="button"
                          className="btn btn-sm"
                          disabled={busy}
                          onClick={() =>
                            void handlePluginOp('plugin.logout', { id: target.item.id }, `Disconnected ${target.item.name}.`)
                          }
                        >
                          Disconnect
                        </button>
                      )}
                    </div>
                  )}
                </div>
              </div>

              <div>
                <div className="field-label" style={{ marginBottom: 6 }}>
                  Tools ({target.item.tools.length})
                </div>
                {target.item.tools.length === 0 ? (
                  <p className="field-hint" style={{ margin: 0 }}>No tools declared.</p>
                ) : (
                  <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
                    {target.item.tools.map((tool) => (
                      <div key={tool.id || tool.name} className="card card-compact" style={{ padding: '8px 10px' }}>
                        <div className="row-actions" style={{ justifyContent: 'space-between', gap: 8 }}>
                          <strong style={{ fontSize: 13 }}>{tool.label || tool.name}</strong>
                          <span className={`badge ${tool.tier === 'effect' ? 'badge-warn' : ''}`}>
                            {tool.tier === 'effect' ? 'Requires Approval' : 'Read'}
                          </span>
                        </div>
                        {tool.description && <div className="field-hint" style={{ marginTop: 2 }}>{tool.description}</div>}
                      </div>
                    ))}
                  </div>
                )}
              </div>

              <div>
                <div className="field-label" style={{ marginBottom: 6 }}>Network Egress Allowlist</div>
                {target.item.egress.length === 0 ? (
                  <p className="field-hint" style={{ margin: 0 }}>No fixed outbound hosts declared.</p>
                ) : (
                  <div className="row-actions" style={{ flexWrap: 'wrap', gap: 6 }}>
                    {target.item.egress.map((host) => (
                      <span key={host} className="badge mono">{host}</span>
                    ))}
                  </div>
                )}
              </div>

              <div>
                <div className="field-label" style={{ marginBottom: 6 }}>Enabled for Personas</div>
                <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
                  {displayPersonas.map((persona) => {
                    const checked = target.item.enabled_personas.includes(persona.id);
                    return (
                      <label
                        key={persona.id}
                        className="row-actions"
                        style={{ gap: 8, cursor: 'pointer', fontSize: 13 }}
                      >
                        <input
                          type="checkbox"
                          checked={checked}
                          disabled={busy}
                          data-testid={`drawer-persona-toggle-${persona.id}`}
                          onChange={(e) => void handleTogglePersonaPlugin(target.item, persona.id, e.target.checked)}
                        />
                        <span>{persona.name}</span>
                      </label>
                    );
                  })}
                </div>
              </div>

              <div className="row-actions" style={{ justifyContent: 'space-between', borderTop: '1px solid var(--border-subtle)', paddingTop: 12 }}>
                <div className="row-actions" style={{ gap: 8 }}>
                  {target.item.enabled && (
                    <button
                      type="button"
                      className="btn btn-sm"
                      disabled={busy}
                      onClick={() =>
                        void handlePluginOp('plugin.disable', { id: target.item.id }, `Disabled ${target.item.name}.`)
                      }
                    >
                      Disable
                    </button>
                  )}
                  <button
                    type="button"
                    className="btn btn-danger btn-sm"
                    disabled={busy}
                    onClick={() =>
                      void handlePluginOp('plugin.remove', { id: target.item.id }, `Removed ${target.item.name}.`, true)
                    }
                  >
                    Remove
                  </button>
                </div>
                <button type="button" className="btn btn-sm" onClick={onClose}>
                  Done
                </button>
              </div>
            </>
          ) : (
            <>
              <div className="card card-compact">
                <div className="field-label">Connection Target</div>
                <div className="mono" style={{ fontSize: 12.5, wordBreak: 'break-all', marginTop: 2 }}>
                  {target.item.target_summary || '—'}
                </div>
              </div>

              <div className="row-actions" style={{ justifyContent: 'space-between', flexWrap: 'wrap', gap: 8 }}>
                <span className={`badge ${target.item.trusted ? 'badge-success' : 'badge-warn'}`}>
                  {target.item.trusted ? 'Trusted' : target.item.trust_state}
                </span>
                <div className="row-actions" style={{ gap: 8 }}>
                  {!target.item.trusted ? (
                    <button
                      type="button"
                      className="btn btn-primary btn-sm"
                      disabled={busy}
                      data-testid="drawer-approve-mcp-btn"
                      onClick={() =>
                        void handlePluginOp(
                          'mcp.trust.approve',
                          { server: target.item.name },
                          `Approved trust for MCP server ${target.item.name}.`,
                          true,
                        )
                      }
                    >
                      Approve Trust
                    </button>
                  ) : (
                    <button
                      type="button"
                      className="btn btn-danger btn-sm"
                      disabled={busy}
                      onClick={() =>
                        void handlePluginOp(
                          'mcp.trust.revoke',
                          { server: target.item.name },
                          `Revoked trust for MCP server ${target.item.name}.`,
                        )
                      }
                    >
                      Revoke Trust
                    </button>
                  )}
                </div>
              </div>

              <div>
                <div className="field-label" style={{ marginBottom: 6 }}>
                  Pinned Tools ({target.item.tools.length})
                </div>
                {target.item.tools.length === 0 ? (
                  <p className="field-hint" style={{ margin: 0 }}>No tools pinned yet. Approve trust to discover and pin tools.</p>
                ) : (
                  <div className="row-actions" style={{ flexWrap: 'wrap', gap: 6 }}>
                    {target.item.tools.map((toolName) => (
                      <span key={toolName} className="badge mono">{toolName}</span>
                    ))}
                  </div>
                )}
              </div>

              <div>
                <div className="field-label" style={{ marginBottom: 6 }}>Enabled for Personas</div>
                <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
                  {displayPersonas.map((persona) => {
                    const checked = target.item.enabled_personas.includes(persona.id);
                    return (
                      <label key={persona.id} className="row-actions" style={{ gap: 8, cursor: 'pointer', fontSize: 13 }}>
                        <input
                          type="checkbox"
                          checked={checked}
                          disabled={busy}
                          data-testid={`drawer-mcp-persona-toggle-${persona.id}`}
                          onChange={(e) => void handleTogglePersonaMcp(target.item, persona.id, e.target.checked)}
                        />
                        <span>{persona.name}</span>
                      </label>
                    );
                  })}
                </div>
              </div>

              <div className="row-actions" style={{ justifyContent: 'flex-end' }}>
                <button type="button" className="btn btn-sm" onClick={onClose}>
                  Done
                </button>
              </div>
            </>
          )}
        </div>
      </div>
    </div>
  );
}
