import { useCallback, useEffect, useState } from 'react';
import type { AuraWorkspaceClient } from '../../api/client';
import type { MeshStatusSummary, NodeTarget } from '../../api/types';
import { AddNodeModal } from '../../components/AddNodeModal';
import { GlobeIcon, PlusIcon, RefreshIcon, ServerNodeIcon, ShieldLockIcon } from '../../components/Icons';
import { extractRows } from '../ops/operationParsers';

interface MeshPeerRow {
  id: string;
  name: string;
  role: string;
  status: string;
}

interface MeshSettingsScreenProps {
  client: AuraWorkspaceClient;
  deviceId?: string;
  meshStatus?: MeshStatusSummary;
  initialTargets?: NodeTarget[];
  onTargetsUpdated?: (targets: NodeTarget[]) => void;
}

export function MeshSettingsScreen({
  client,
  deviceId,
  meshStatus,
  initialTargets,
  onTargetsUpdated,
}: MeshSettingsScreenProps) {
  const [targets, setTargets] = useState<NodeTarget[]>(initialTargets || []);
  const [meshPeers, setMeshPeers] = useState<MeshPeerRow[]>([]);
  const [pairModalOpen, setPairModalOpen] = useState(false);
  const [busyAction, setBusyAction] = useState<string | null>(null);
  const [notice, setNotice] = useState<{ kind: 'success' | 'danger'; text: string } | null>(null);

  const loadMeshState = useCallback(async () => {
    const [targetList, peersRes] = await Promise.all([
      client.listNodeTargets().catch(() => null),
      client.executeOperation('mesh.peers-list', { input: {} }).catch(() => null),
    ]);
    if (targetList) {
      setTargets(targetList);
      onTargetsUpdated?.(targetList);
    }
    if (peersRes?.data) {
      const rows = extractRows(peersRes.data, 'peers').map((row) => ({
        id: String(row.node_id || row.id || row.peer_id || row.mesh_node_id || ''),
        name: String(row.name || row.display_name || row.node_id || row.id || 'Peer'),
        role: String(row.role || 'standby'),
        status: String(row.status || row.state || 'pending'),
      }));
      setMeshPeers(rows.filter((r) => Boolean(r.id)));
    }
  }, [client, onTargetsUpdated]);

  useEffect(() => {
    void loadMeshState();
  }, [loadMeshState]);

  const meshNodes = targets.filter((t) => t.device_role === 'standalone' || Boolean(t.mesh_node_id));

  const handleSyncNow = async () => {
    setNotice(null);
    setBusyAction('sync');
    try {
      await client.executeOperation('mesh.sync-now', { input: {} });
      setNotice({ kind: 'success', text: 'Mesh synchronization triggered.' });
      await loadMeshState();
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Mesh sync failed.' });
    } finally {
      setBusyAction(null);
    }
  };

  const handleLeaderFailover = async () => {
    const targetNodeId =
      meshNodes[0]?.mesh_node_id ||
      meshPeers[0]?.id ||
      deviceId ||
      '';
    if (!targetNodeId) {
      setNotice({ kind: 'danger', text: 'Pair a standalone mesh node before triggering leader failover.' });
      return;
    }
    setNotice(null);
    setBusyAction('failover');
    try {
      await client.executeUnlockedOperation('mesh.failover', { target_node_id: targetNodeId }, { deviceId });
      setNotice({ kind: 'success', text: 'Leader failover completed for this station.' });
      await loadMeshState();
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Leader failover failed.' });
    } finally {
      setBusyAction(null);
    }
  };

  const handlePeerAction = async (peer: MeshPeerRow, action: 'revoke') => {
    setNotice(null);
    setBusyAction(`peer:${peer.id}`);
    try {
      await client.executeUnlockedOperation('mesh.peers-revoke', { node_id: peer.id }, { deviceId });
      setNotice({ kind: 'success', text: `Revoked mesh peer ${peer.name}.` });
      await loadMeshState();
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : `Failed to ${action} peer.` });
    } finally {
      setBusyAction(null);
    }
  };

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 16 }} data-testid="settings-mesh-screen">
      <div className="card">
        <div className="card-header">
          <div>
            <h2 className="card-title">Mesh &amp; Sync</h2>
            <p className="card-subtitle">
              End-to-end encrypted sync across your paired Aura stations so only one primary station runs scheduled tasks at a time.
            </p>
          </div>
          <div className="row-actions" style={{ flexWrap: 'wrap' }}>
            <span className="badge badge-global mono">
              {meshStatus?.enabled ? `${meshStatus.role} · epoch ${meshStatus.fencing_epoch}` : 'Single Node'}
            </span>
            <button
              type="button"
              className="btn btn-sm"
              disabled={busyAction !== null}
              onClick={() => void handleSyncNow()}
              data-testid="mesh-sync-now-btn"
            >
              <RefreshIcon size={14} />
              <span>Sync Now</span>
            </button>
            <button
              type="button"
              className="btn btn-sm"
              disabled={busyAction !== null}
              onClick={() => void handleLeaderFailover()}
              data-testid="mesh-failover-btn"
            >
              <span>Leader Failover</span>
            </button>
            <button
              type="button"
              className="btn btn-primary btn-sm"
              onClick={() => setPairModalOpen(true)}
              data-testid="open-pair-mesh-modal-btn"
            >
              <PlusIcon size={14} />
              <span>Add / Pair Node</span>
            </button>
          </div>
        </div>

        {notice && (
          <div className={`banner ${notice.kind === 'danger' ? 'banner-danger' : 'banner-success'}`} role="status">
            <span>{notice.text}</span>
            <button type="button" className="btn btn-ghost btn-sm" onClick={() => setNotice(null)}>
              Dismiss
            </button>
          </div>
        )}

        <div className="grid-3">
          <div className="card card-compact">
            <span className="field-hint">Station Role</span>
            <strong className="row-actions">
              {!meshStatus?.enabled || meshStatus.is_leader ? <GlobeIcon size={15} /> : <ServerNodeIcon size={15} />}
              <span className="mono">{meshStatus?.enabled ? meshStatus.role : 'primary'}</span>
            </strong>
            <span className="field-hint">
              {!meshStatus?.enabled
                ? 'Standalone Single Node (Mesh Sync Disabled)'
                : meshStatus.is_leader
                  ? 'Leader Lease Active'
                  : 'Standby Fenced (Zero Duplicate Cron)'}
            </span>
          </div>
          <div className="card card-compact">
            <span className="field-hint">Leadership Round</span>
            <strong className="mono">#{meshStatus?.fencing_epoch ?? 0}</strong>
            <span className="field-hint">Prevents duplicate background runs</span>
          </div>
          <div className="card card-compact">
            <span className="field-hint">Encrypted Peers</span>
            <strong className="mono">{meshStatus?.peer_count ?? Math.max(meshNodes.length, meshPeers.length)}</strong>
            <span className="field-hint">Relay never sees your plaintext messages</span>
          </div>
        </div>

        <div className="banner" role="note" style={{ marginTop: 4 }}>
          <div className="row-actions">
            <ShieldLockIcon size={16} />
            <span>
              Additional stations paired via <strong>Add / Pair Node</strong> join in standby mode so schedules,
              proactive briefs, and bots never run twice.
            </span>
          </div>
        </div>

        {meshPeers.length > 0 && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
            <strong style={{ fontSize: 13.5 }}>Mesh Peers ({meshPeers.length})</strong>
            {meshPeers.map((peer) => (
              <div key={peer.id} className="card card-compact" data-testid={`mesh-peer-${peer.id}`}>
                <div className="card-header">
                  <div>
                    <strong>{peer.name}</strong>{' '}
                    <span className="field-hint">({peer.role})</span>
                  </div>
                  <div className="row-actions">
                    <span className="badge">{peer.status}</span>
                    <button
                      type="button"
                      className="btn btn-danger btn-sm"
                      disabled={busyAction !== null}
                      onClick={() => void handlePeerAction(peer, 'revoke')}
                    >
                      Revoke
                    </button>
                  </div>
                </div>
              </div>
            ))}
          </div>
        )}

        {meshNodes.length > 0 && (
          <div className="table-wrap">
            <table className="table">
              <thead>
                <tr>
                  <th>Standalone Mesh Node</th>
                  <th>Mesh ID</th>
                  <th>Status</th>
                  <th>Remote Exec</th>
                </tr>
              </thead>
              <tbody>
                {meshNodes.map((n) => (
                  <tr key={n.device_id}>
                    <td>
                      <strong>{n.name}</strong> <span className="mono field-hint">({n.os_platform})</span>
                    </td>
                    <td className="mono">{n.mesh_node_id || 'pending'}</td>
                    <td>
                      <span className={`badge ${n.online ? 'badge-success' : ''}`}>
                        {n.mesh_status || (n.online ? 'Standby · Online' : 'Offline')}
                      </span>
                    </td>
                    <td>
                      <span className="badge mono">{n.remote_exec_enabled ? 'Opted-In' : 'Local Only'}</span>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>

      <AddNodeModal
        open={pairModalOpen}
        client={client}
        initialRole="standalone"
        initialIncludeMesh
        onClose={() => {
          setPairModalOpen(false);
          void loadMeshState();
        }}
      />
    </div>
  );
}
