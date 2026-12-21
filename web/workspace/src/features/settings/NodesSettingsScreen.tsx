import { useCallback, useEffect, useState } from 'react';
import type { AuraWorkspaceClient } from '../../api/client';
import type {
  DesktopDeviceRoleSnapshot,
  DesktopWorkspaceEntry,
  NodeTarget,
} from '../../api/types';
import { AddNodeModal } from '../../components/AddNodeModal';
import {
  AlertTriangleIcon,
  FolderIcon,
  PlusIcon,
  RefreshIcon,
  ServerNodeIcon,
  TrashIcon,
} from '../../components/Icons';

interface NodesSettingsScreenProps {
  client: AuraWorkspaceClient;
  initialTargets?: NodeTarget[];
  onTargetsUpdated?: (targets: NodeTarget[]) => void;
  onNotice?: (notice: { kind: 'success' | 'danger'; text: string }) => void;
}

function postureBadge(posture: NodeTarget['sandbox_posture']) {
  if (posture === 'linux_landlock') {
    return { label: 'linux_landlock', tone: 'badge-success' };
  }
  return { label: 'host_os_core', tone: 'badge-warn' };
}

function isComputeNodeTarget(node: NodeTarget): boolean {
  const platform = (node.os_platform || '').trim().toLowerCase();
  if (platform === 'web') {
    return false;
  }
  const maybePlatform = (node as NodeTarget & { platform?: string }).platform;
  if (typeof maybePlatform === 'string' && maybePlatform.trim().toLowerCase() === 'web') {
    return false;
  }
  const role = (node.device_role || '').trim().toLowerCase();
  return role !== 'companion';
}

export function NodesSettingsScreen({
  client,
  initialTargets,
  onTargetsUpdated,
  onNotice,
}: NodesSettingsScreenProps) {
  const [targets, setTargets] = useState<NodeTarget[]>(() => (initialTargets || []).filter(isComputeNodeTarget));
  const [loading, setLoading] = useState(!initialTargets);
  const [addModalOpen, setAddModalOpen] = useState(false);
  const [busyKey, setBusyKey] = useState<string | null>(null);

  const [desktopRole, setDesktopRole] = useState<DesktopDeviceRoleSnapshot | null>(null);
  const [roleDraft, setRoleDraft] = useState<'companion' | 'executor_node' | 'standalone_mesh'>('companion');
  const [remoteExecDraft, setRemoteExecDraft] = useState(false);
  const [stationUrlDraft, setStationUrlDraft] = useState('');
  const [workspacesDraft, setWorkspacesDraft] = useState<DesktopWorkspaceEntry[]>([]);
  const [newAlias, setNewAlias] = useState('');
  const [newLabel, setNewLabel] = useState('');
  const [newPath, setNewPath] = useState('');
  const [newReadOnly, setNewReadOnly] = useState(false);

  const refreshTargets = useCallback(async () => {
    setLoading(true);
    try {
      const list = (await client.listNodeTargets()).filter(isComputeNodeTarget);
      setTargets(list);
      onTargetsUpdated?.(list);
    } catch (err) {
      onNotice?.({
        kind: 'danger',
        text: err instanceof Error ? err.message : 'Failed to load compute nodes',
      });
    } finally {
      setLoading(false);
    }
  }, [client, onNotice, onTargetsUpdated]);

  useEffect(() => {
    void refreshTargets();
  }, [refreshTargets]);

  useEffect(() => {
    if (client.bridge.mode !== 'tauri' || !client.bridge.getDeviceRoleConfig) return;
    void client.bridge
      .getDeviceRoleConfig()
      .then((snap) => {
        setDesktopRole(snap);
        setRoleDraft(snap.device_role);
        setRemoteExecDraft(snap.remote_exec_enabled);
        setStationUrlDraft(snap.primary_station_url || '');
        setWorkspacesDraft(snap.workspaces || []);
      })
      .catch(() => undefined);
  }, [client]);

  const handleApproveWorkspace = async (deviceId: string, alias: string) => {
    setBusyKey(`${deviceId}:${alias}`);
    try {
      const res = await client.approveNodeWorkspace(deviceId, alias);
      onNotice?.({
        kind: 'success',
        text: `Shared folder approval card opened (${res.approval_token_id || alias}). Confirm it in Approvals Inbox.`,
      });
      await refreshTargets();
    } catch (err) {
      onNotice?.({
        kind: 'danger',
        text: err instanceof Error ? err.message : 'Failed to request shared folder approval',
      });
    } finally {
      setBusyKey(null);
    }
  };

  const handleDisableWorkspace = async (deviceId: string, alias: string) => {
    setBusyKey(`${deviceId}:${alias}`);
    try {
      await client.disableNodeWorkspace(deviceId, alias);
      onNotice?.({ kind: 'success', text: `Disabled shared folder ${alias} on ${deviceId}.` });
      await refreshTargets();
    } catch (err) {
      onNotice?.({
        kind: 'danger',
        text: err instanceof Error ? err.message : 'Failed to disable shared folder',
      });
    } finally {
      setBusyKey(null);
    }
  };

  const handleSaveDesktopRole = async () => {
    if (!client.bridge.updateDeviceRoleConfig) return;
    setBusyKey('desktop_role');
    try {
      const updated = await client.bridge.updateDeviceRoleConfig({
        device_role: roleDraft,
        remote_exec_enabled: roleDraft === 'executor_node' ? true : remoteExecDraft,
        workspaces: workspacesDraft,
        primary_station_url: stationUrlDraft.trim() || undefined,
      });
      setDesktopRole(updated);
      onNotice?.({ kind: 'success', text: `Saved local desktop role (${updated.device_role}).` });
    } catch (err) {
      onNotice?.({
        kind: 'danger',
        text: err instanceof Error ? err.message : 'Failed to update desktop device role',
      });
    } finally {
      setBusyKey(null);
    }
  };

  const handleAddWorkspaceRow = () => {
    const alias = newAlias.trim();
    const path = newPath.trim();
    if (!alias || !path) return;
    setWorkspacesDraft((prev) => [
      ...prev.filter((w) => w.alias !== alias),
      { alias, label: newLabel.trim() || alias, path, read_only: newReadOnly },
    ]);
    setNewAlias('');
    setNewLabel('');
    setNewPath('');
    setNewReadOnly(false);
  };

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 16 }} data-testid="settings-nodes-screen">
      <div className="card">
        <div className="card-header">
          <div>
            <h2 className="card-title">Nodes</h2>
            <p className="card-subtitle">
              Manage Primary Station, Executor Nodes, and Standalone + E2EE Mesh compute workstations. Browser sessions
              and companion apps are managed separately under Active Sessions &amp; Apps.
            </p>
          </div>
          <div className="row-actions">
            <button type="button" className="btn btn-sm" onClick={() => void refreshTargets()} disabled={loading}>
              <RefreshIcon size={14} />
              <span>Refresh</span>
            </button>
            <button
              type="button"
              className="btn btn-primary btn-sm"
              onClick={() => setAddModalOpen(true)}
              data-testid="open-add-node-modal-btn"
            >
              <PlusIcon size={14} />
              <span>Add / Pair Node</span>
            </button>
          </div>
        </div>

        {targets.length === 0 ? (
          <p className="card-subtitle">
            {loading
              ? 'Loading compute nodes...'
              : 'No compute nodes paired yet. Click Add / Pair Node to generate a role-bound pairing code.'}
          </p>
        ) : (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
            {targets.map((node) => {
              const posture = postureBadge(node.sandbox_posture);
              return (
                <div key={node.device_id} className="card card-compact" data-testid={`settings-node-${node.device_id}`}>
                  <div className="card-header">
                    <div className="row-actions">
                      <span
                        className={`status-dot ${
                          node.panic_halted ? 'danger' : node.online ? 'online' : ''
                        }`}
                      />
                      <ServerNodeIcon size={16} />
                      <strong>{node.name}</strong>
                      <code className="mono field-hint">{node.device_id}</code>
                    </div>
                    <div className="row-actions" style={{ gap: 6 }}>
                      <span className="badge badge-node mono">{node.device_role}</span>
                      <span className={`badge mono ${posture.tone}`}>{posture.label}</span>
                      <span
                        className={`badge ${
                          node.panic_halted ? 'badge-danger' : node.online ? 'badge-success' : ''
                        }`}
                      >
                        {node.panic_halted ? 'Panic Halted' : node.online ? 'Online' : 'Offline'}
                      </span>
                    </div>
                  </div>

                  <div className="row-actions" style={{ gap: 12 }}>
                    <span className="field-hint mono">OS: {node.os_platform}</span>
                    <span className="field-hint">
                      Remote Exec: <strong>{node.remote_exec_enabled ? 'Enabled' : 'Disabled'}</strong>
                    </span>
                    {node.mesh_node_id && (
                      <span className="badge badge-global mono">Mesh: {node.mesh_node_id}</span>
                    )}
                    {node.manifest_drift && (
                      <span className="badge badge-danger">
                        <AlertTriangleIcon size={12} /> Manifest Drift — Re-approval Required
                      </span>
                    )}
                  </div>

                  {node.workspaces && node.workspaces.length > 0 && (
                    <div className="table-wrap">
                      <table className="table">
                        <thead>
                          <tr>
                            <th>Shared Folder</th>
                            <th>Root Path</th>
                            <th>Access</th>
                            <th>Status</th>
                            <th />
                          </tr>
                        </thead>
                        <tbody>
                          {node.workspaces.map((ws) => {
                            const key = `${node.device_id}:${ws.workspace_alias}`;
                            return (
                              <tr key={ws.workspace_alias}>
                                <td className="mono">
                                  <strong>{ws.workspace_alias}</strong>
                                  {ws.label && ws.label !== ws.workspace_alias && (
                                    <span className="field-hint"> · {ws.label}</span>
                                  )}
                                </td>
                                <td className="mono" style={{ fontSize: 12 }}>
                                  {ws.root_path}
                                </td>
                                <td>
                                  <span className="badge mono">{ws.read_only ? 'Read-only' : 'Read/Write'}</span>
                                </td>
                                <td>
                                  <span className={`badge ${ws.owner_enabled ? 'badge-success' : 'badge-warn'}`}>
                                    {ws.owner_enabled ? 'Approved' : 'Pending Approval'}
                                  </span>
                                </td>
                                <td style={{ textAlign: 'right' }}>
                                  {ws.owner_enabled ? (
                                    <button
                                      type="button"
                                      className="btn btn-sm"
                                      disabled={busyKey === key}
                                      onClick={() => void handleDisableWorkspace(node.device_id, ws.workspace_alias)}
                                    >
                                      Disable
                                    </button>
                                  ) : (
                                    <button
                                      type="button"
                                      className="btn btn-primary btn-sm"
                                      disabled={busyKey === key}
                                      onClick={() => void handleApproveWorkspace(node.device_id, ws.workspace_alias)}
                                    >
                                      Approve
                                    </button>
                                  )}
                                </td>
                              </tr>
                            );
                          })}
                        </tbody>
                      </table>
                    </div>
                  )}
                </div>
              );
            })}
          </div>
        )}
      </div>

      {client.bridge.mode === 'tauri' && desktopRole && (
        <div className="card" data-testid="desktop-role-switcher">
          <div className="card-header">
            <div>
              <h2 className="card-title">This Desktop&apos;s Role &amp; Shared Folders</h2>
              <p className="card-subtitle">
                Configure whether this machine runs as a lightweight Executor Node (zero local LLM/DB) or Standalone +
                E2EE Mesh Standby.
              </p>
            </div>
            <span className={`badge mono ${desktopRole.sandbox_posture === 'linux_landlock' ? 'badge-success' : 'badge-warn'}`}>
              {desktopRole.sandbox_posture}
            </span>
          </div>

          <div className="segmented" role="group" aria-label="Desktop device role">
            {(
              [
                { id: 'executor_node', label: 'Executor Node' },
                { id: 'standalone_mesh', label: 'Standalone + E2EE Mesh Standby' },
                { id: 'companion', label: 'Companion' },
              ] as const
            ).map((opt) => (
              <button
                key={opt.id}
                type="button"
                className="segmented-btn"
                aria-pressed={roleDraft === opt.id}
                onClick={() => setRoleDraft(opt.id)}
              >
                {opt.label}
              </button>
            ))}
          </div>

          {roleDraft === 'standalone_mesh' && (
            <label className="row-actions" style={{ cursor: 'pointer' }}>
              <input
                type="checkbox"
                checked={remoteExecDraft}
                onChange={(e) => setRemoteExecDraft(e.target.checked)}
              />
              <span>Allow Remote Execution dispatches from Primary Station while online</span>
            </label>
          )}

          <div className="field">
            <label className="field-label" htmlFor="desktop-station-url">
              Primary Station URL
            </label>
            <input
              id="desktop-station-url"
              className="input input-sm mono"
              placeholder="https://aura.example.com"
              value={stationUrlDraft}
              onChange={(e) => setStationUrlDraft(e.target.value)}
            />
          </div>

          <div className="field">
            <span className="field-label">Approved Shared Folders</span>
            {workspacesDraft.map((ws) => (
              <div key={ws.alias} className="row-actions" style={{ justifyContent: 'space-between' }}>
                <span className="mono" style={{ fontSize: 12.5 }}>
                  <FolderIcon size={13} /> {ws.alias}: {ws.path} {ws.read_only ? '[RO]' : '[RW]'}
                </span>
                <button
                  type="button"
                  className="btn btn-ghost btn-icon"
                  aria-label={`Remove shared folder ${ws.alias}`}
                  onClick={() => setWorkspacesDraft((prev) => prev.filter((w) => w.alias !== ws.alias))}
                >
                  <TrashIcon size={14} />
                </button>
              </div>
            ))}
            <div className="row-actions">
              <input
                className="input input-sm mono"
                placeholder="alias"
                value={newAlias}
                onChange={(e) => setNewAlias(e.target.value)}
                style={{ maxWidth: 120 }}
              />
              <input
                className="input input-sm"
                placeholder="label"
                value={newLabel}
                onChange={(e) => setNewLabel(e.target.value)}
                style={{ maxWidth: 140 }}
              />
              <input
                className="input input-sm mono"
                placeholder="/path/to/folder"
                value={newPath}
                onChange={(e) => setNewPath(e.target.value)}
              />
              <label className="row-actions" style={{ gap: 4 }}>
                <input
                  type="checkbox"
                  checked={newReadOnly}
                  onChange={(e) => setNewReadOnly(e.target.checked)}
                />
                <span className="field-hint">RO</span>
              </label>
              <button type="button" className="btn btn-sm" onClick={handleAddWorkspaceRow}>
                Add Folder
              </button>
            </div>
          </div>

          <div className="row-actions" style={{ justifyContent: 'flex-end' }}>
            <button
              type="button"
              className="btn btn-primary btn-sm"
              disabled={busyKey === 'desktop_role'}
              onClick={() => void handleSaveDesktopRole()}
            >
              Save Desktop Role
            </button>
          </div>
        </div>
      )}

      <AddNodeModal
        open={addModalOpen}
        client={client}
        initialRole="executor"
        initialIncludeMesh={false}
        onClose={() => {
          setAddModalOpen(false);
          void refreshTargets();
        }}
      />
    </div>
  );
}
