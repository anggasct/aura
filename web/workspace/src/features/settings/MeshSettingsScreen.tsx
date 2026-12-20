import { useEffect, useState } from 'react';
import type { AuraWorkspaceClient } from '../../api/client';
import type { MeshStatusSummary, NodeTarget } from '../../api/types';
import { AddNodeModal } from '../../components/AddNodeModal';
import { GlobeIcon, PlusIcon, ServerNodeIcon, ShieldLockIcon } from '../../components/Icons';

interface MeshSettingsScreenProps {
  client: AuraWorkspaceClient;
  meshStatus?: MeshStatusSummary;
  initialTargets?: NodeTarget[];
  onTargetsUpdated?: (targets: NodeTarget[]) => void;
}

export function MeshSettingsScreen({
  client,
  meshStatus,
  initialTargets,
  onTargetsUpdated,
}: MeshSettingsScreenProps) {
  const [targets, setTargets] = useState<NodeTarget[]>(initialTargets || []);
  const [pairModalOpen, setPairModalOpen] = useState(false);

  useEffect(() => {
    void client
      .listNodeTargets()
      .then((list) => {
        setTargets(list);
        onTargetsUpdated?.(list);
      })
      .catch(() => undefined);
  }, [client, onTargetsUpdated]);

  const meshNodes = targets.filter((t) => t.device_role === 'standalone' || Boolean(t.mesh_node_id));

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 16 }} data-testid="settings-mesh-screen">
      <div className="card">
        <div className="card-header">
          <div>
            <h2 className="card-title">Mesh &amp; Sync</h2>
            <p className="card-subtitle">
              End-to-end encrypted causal log sync across Standalone Aura workstations under single-leader fencing.
            </p>
          </div>
          <div className="row-actions">
            <span className="badge badge-global mono">
              {meshStatus?.enabled ? `${meshStatus.role} · epoch ${meshStatus.fencing_epoch}` : 'Single Node'}
            </span>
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
            <span className="field-hint">Fencing Epoch</span>
            <strong className="mono">#{meshStatus?.fencing_epoch ?? 0}</strong>
            <span className="field-hint">Monotonic single-leader protection</span>
          </div>
          <div className="card card-compact">
            <span className="field-hint">E2EE Peers</span>
            <strong className="mono">{meshStatus?.peer_count ?? meshNodes.length}</strong>
            <span className="field-hint">Blind relay never sees plaintext</span>
          </div>
        </div>

        <div className="banner" role="note" style={{ marginTop: 4 }}>
          <div className="row-actions">
            <ShieldLockIcon size={16} />
            <span>
              Standalone nodes enrolled via <strong>Add / Pair Node</strong> join strictly in{' '}
              <code className="mono">standby</code> role so cron schedules, proactive jobs, and bots never double-fire.
            </span>
          </div>
        </div>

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
          void client
            .listNodeTargets()
            .then((list) => {
              setTargets(list);
              onTargetsUpdated?.(list);
            })
            .catch(() => undefined);
        }}
      />
    </div>
  );
}
