import { useCallback, useEffect, useState } from 'react';
import type { AuraWorkspaceClient } from '../../api/client';
import { RefreshIcon, ShieldLockIcon } from '../../components/Icons';
import {
  parseFederationPeers,
  parseFederationTasks,
  parseMcpServers,
  parsePlugins,
  type FederationPeerView,
  type FederationTaskView,
  type McpServerView,
  type PluginView,
} from '../ops/operationParsers';

interface IntegrationsTrustPanelProps {
  client: AuraWorkspaceClient;
  deviceId?: string;
}

type TrustTab = 'plugins' | 'mcp' | 'federation';

export function IntegrationsTrustPanel({ client, deviceId }: IntegrationsTrustPanelProps) {
  const [tab, setTab] = useState<TrustTab>('plugins');
  const [plugins, setPlugins] = useState<PluginView[]>([]);
  const [mcpServers, setMcpServers] = useState<McpServerView[]>([]);
  const [peers, setPeers] = useState<FederationPeerView[]>([]);
  const [tasks, setTasks] = useState<FederationTaskView[]>([]);
  const [loading, setLoading] = useState(true);
  const [busyId, setBusyId] = useState<string | null>(null);
  const [notice, setNotice] = useState<{ kind: 'success' | 'danger'; text: string } | null>(null);

  const loadAll = useCallback(async () => {
    setLoading(true);
    try {
      const [plugRes, mcpRes, peerRes, taskRes] = await Promise.all([
        client.executeOperation('plugin.list', { input: {} }).catch(() => null),
        client.executeOperation('mcp.list', { input: {} }).catch(() => null),
        client.executeOperation('federation.peers-list', { input: {} }).catch(() => null),
        client.executeOperation('federation.tasks-list', { input: {} }).catch(() => null),
      ]);
      setPlugins(parsePlugins(plugRes?.data));
      setMcpServers(parseMcpServers(mcpRes?.data));
      setPeers(parseFederationPeers(peerRes?.data));
      setTasks(parseFederationTasks(taskRes?.data));
    } finally {
      setLoading(false);
    }
  }, [client]);

  useEffect(() => {
    void loadAll();
  }, [loadAll]);

  const runAction = async (
    key: string,
    opId: string,
    input: Record<string, unknown>,
    successMsg: string,
    unlocked = false,
  ) => {
    setNotice(null);
    setBusyId(key);
    try {
      if (unlocked) {
        await client.executeUnlockedOperation(opId, input, { deviceId });
      } else {
        await client.executeOperation(opId, { input });
      }
      setNotice({ kind: 'success', text: successMsg });
      await loadAll();
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Action failed.' });
    } finally {
      setBusyId(null);
    }
  };

  const handleApprovePlugin = async (plugin: PluginView) => {
    setNotice(null);
    setBusyId(`plugin-approve:${plugin.id}`);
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
        setNotice({
          kind: 'danger',
          text: `Could not verify the integrity digest for plugin "${plugin.name}".`,
        });
        return;
      }
      await client.executeUnlockedOperation('plugin.approve', { id: plugin.id, digest }, { deviceId });
      setNotice({ kind: 'success', text: `Approved plugin ${plugin.name}.` });
      await loadAll();
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to approve plugin.' });
    } finally {
      setBusyId(null);
    }
  };

  return (
    <div className="card" data-testid="integrations-trust-panel">
      <div className="card-header">
        <div>
          <h2 className="card-title">Integrations &amp; Trust</h2>
          <p className="card-subtitle">
            Approve or disable installed plugins, manage MCP server tool trust, and review federated peers.
          </p>
        </div>
        <button type="button" className="btn btn-sm" onClick={() => void loadAll()} disabled={loading}>
          <RefreshIcon size={14} />
          <span>{loading ? 'Loading…' : 'Refresh'}</span>
        </button>
      </div>

      <div className="segmented" role="tablist" aria-label="Integrations trust tabs">
        <button
          type="button"
          role="tab"
          className="segmented-btn"
          aria-selected={tab === 'plugins'}
          onClick={() => setTab('plugins')}
        >
          Plugins ({plugins.length})
        </button>
        <button
          type="button"
          role="tab"
          className="segmented-btn"
          aria-selected={tab === 'mcp'}
          onClick={() => setTab('mcp')}
        >
          MCP Servers ({mcpServers.length})
        </button>
        <button
          type="button"
          role="tab"
          className="segmented-btn"
          aria-selected={tab === 'federation'}
          onClick={() => setTab('federation')}
        >
          Federation ({peers.length})
        </button>
      </div>

      {notice && (
        <div className={`banner ${notice.kind === 'danger' ? 'banner-danger' : 'banner-success'}`} role="status">
          <span>{notice.text}</span>
          <button type="button" className="btn btn-ghost btn-sm" onClick={() => setNotice(null)}>
            Dismiss
          </button>
        </div>
      )}

      {tab === 'plugins' && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
          {plugins.length === 0 ? (
            <p className="card-subtitle">No plugins installed on this Aura station yet.</p>
          ) : (
            plugins.map((plugin) => (
              <div key={plugin.id} className="card card-compact" data-testid={`plugin-row-${plugin.id}`}>
                <div className="card-header">
                  <div>
                    <strong>{plugin.name}</strong>{' '}
                    {plugin.version && <span className="field-hint">v{plugin.version}</span>}
                    {plugin.summary && <div className="field-hint">{plugin.summary}</div>}
                  </div>
                  <div className="row-actions">
                    <span className={`badge ${plugin.pendingApproval ? 'badge-warn' : plugin.enabled ? 'badge-success' : ''}`}>
                      {plugin.pendingApproval ? 'Needs Approval' : plugin.status}
                    </span>
                    {plugin.pendingApproval && (
                      <button
                        type="button"
                        className="btn btn-primary btn-sm"
                        disabled={busyId !== null}
                        onClick={() => void handleApprovePlugin(plugin)}
                      >
                        Approve
                      </button>
                    )}
                    {plugin.enabled && (
                      <button
                        type="button"
                        className="btn btn-sm"
                        disabled={busyId !== null}
                        onClick={() =>
                          void runAction(
                            `plugin-disable:${plugin.id}`,
                            'plugin.disable',
                            { id: plugin.id },
                            `Disabled plugin ${plugin.name}.`,
                          )
                        }
                      >
                        Disable
                      </button>
                    )}
                    <button
                      type="button"
                      className="btn btn-danger btn-sm"
                      disabled={busyId !== null}
                      onClick={() =>
                        void runAction(
                          `plugin-remove:${plugin.id}`,
                          'plugin.remove',
                          { id: plugin.id },
                          `Removed plugin ${plugin.name}.`,
                          true,
                        )
                      }
                    >
                      Remove
                    </button>
                  </div>
                </div>
              </div>
            ))
          )}
        </div>
      )}

      {tab === 'mcp' && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
          {mcpServers.length === 0 ? (
            <p className="card-subtitle">No external MCP servers configured.</p>
          ) : (
            mcpServers.map((srv) => {
              const trusted = srv.trustState.toLowerCase().includes('trust') && !srv.trustState.toLowerCase().includes('untrust');
              return (
                <div key={srv.name} className="card card-compact" data-testid={`mcp-row-${srv.name}`}>
                  <div className="card-header">
                    <div className="row-actions">
                      <ShieldLockIcon size={15} />
                      <div>
                        <strong>{srv.name}</strong>
                        <div className="field-hint">
                          {srv.transport} · {srv.pinnedToolCount} pinned tool(s)
                        </div>
                      </div>
                    </div>
                    <div className="row-actions">
                      <span className={`badge ${trusted ? 'badge-success' : 'badge-warn'}`}>{srv.trustState}</span>
                      {!trusted ? (
                        <button
                          type="button"
                          className="btn btn-primary btn-sm"
                          disabled={busyId !== null}
                          onClick={() =>
                            void runAction(
                              `mcp-approve:${srv.name}`,
                              'mcp.trust.approve',
                              { server: srv.name },
                              `Trusted MCP server ${srv.name}.`,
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
                          disabled={busyId !== null}
                          onClick={() =>
                            void runAction(
                              `mcp-revoke:${srv.name}`,
                              'mcp.trust.revoke',
                              { server: srv.name },
                              `Revoked trust for ${srv.name}.`,
                            )
                          }
                        >
                          Revoke Trust
                        </button>
                      )}
                    </div>
                  </div>
                </div>
              );
            })
          )}
        </div>
      )}

      {tab === 'federation' && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
          {peers.length === 0 && tasks.length === 0 ? (
            <p className="card-subtitle">No federated peers or delegated peer tasks yet.</p>
          ) : (
            <>
              {peers.map((peer) => (
                <div key={peer.id} className="card card-compact" data-testid={`fed-peer-${peer.id}`}>
                  <div className="card-header">
                    <div>
                      <strong>{peer.name}</strong>
                      {peer.endpoint && <div className="field-hint">{peer.endpoint}</div>}
                    </div>
                    <div className="row-actions">
                      <span className="badge">{peer.status}</span>
                      {peer.status.toLowerCase() !== 'approved' && (
                        <button
                          type="button"
                          className="btn btn-primary btn-sm"
                          disabled={busyId !== null}
                          onClick={() =>
                            void runAction(
                              `fed-approve:${peer.id}`,
                              'federation.peers-approve',
                              { name: peer.name },
                              `Approved peer ${peer.name}.`,
                              true,
                            )
                          }
                        >
                          Approve
                        </button>
                      )}
                      <button
                        type="button"
                        className="btn btn-danger btn-sm"
                        disabled={busyId !== null}
                        onClick={() =>
                          void runAction(
                            `fed-revoke:${peer.id}`,
                            'federation.peers-revoke',
                            { name: peer.name },
                            `Revoked peer ${peer.name}.`,
                          )
                        }
                      >
                        Revoke
                      </button>
                    </div>
                  </div>
                </div>
              ))}
              {tasks.map((task) => (
                <div key={task.id} className="card card-compact">
                  <div className="card-header">
                    <span>
                      <strong>{task.summary}</strong> <span className="field-hint">({task.status})</span>
                    </span>
                    <button
                      type="button"
                      className="btn btn-danger btn-sm"
                      disabled={busyId !== null}
                      onClick={() =>
                        void runAction(
                          `fed-task:${task.id}`,
                          'federation.tasks-cancel',
                          { task_id: task.id },
                          'Cancelled federated task.',
                        )
                      }
                    >
                      Cancel Task
                    </button>
                  </div>
                </div>
              ))}
            </>
          )}
        </div>
      )}
    </div>
  );
}
