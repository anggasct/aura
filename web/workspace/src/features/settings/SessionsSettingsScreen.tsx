import { useCallback, useEffect, useMemo, useState } from 'react';
import type { AuraWorkspaceClient } from '../../api/client';
import type { ActiveWebSessionItem, NodeTarget, PairedAppDeviceItem } from '../../api/types';
import {
  FingerprintIcon,
  GlobeIcon,
  LogOutIcon,
  MonitorSmartphoneIcon,
  RefreshIcon,
  ShieldLockIcon,
  SmartphoneIcon,
  TrashIcon,
} from '../../components/Icons';
import { LetAnotherBrowserInModal } from '../auth/BrowserLoginModal';
import { clearAllEncryptedDrafts } from '../auth/draftStorage';

interface SessionsSettingsScreenProps {
  client: AuraWorkspaceClient;
  currentDeviceId?: string;
  canLetBrowserIn?: boolean;
  browserLoginPendingActive?: boolean;
  nodeTargets?: NodeTarget[];
  onBeforeSignOutCurrent?: () => void;
  onSignedOutCurrent?: () => void;
  onOpenConnectPhone?: () => void;
  onNotice?: (notice: { kind: 'success' | 'danger'; text: string }) => void;
}

function isComputeNodeTarget(node: NodeTarget): boolean {
  const platform = (node.os_platform || '').trim().toLowerCase();
  if (platform === 'web') {
    return false;
  }
  const role = (node.device_role || '').trim().toLowerCase();
  return role !== 'companion';
}

function formatLoginMethod(method: string): { label: string; tone: string } {
  switch ((method || '').toLowerCase()) {
    case 'passkey':
      return { label: 'Passkey', tone: 'badge-success' };
    case 'qr':
      return { label: 'QR', tone: 'badge-accent' };
    case 'cli':
      return { label: 'CLI', tone: 'badge-warn' };
    case 'browser':
      return { label: 'Browser', tone: 'badge-accent' };
    default:
      return { label: 'Paired', tone: '' };
  }
}

function formatPlatformLabel(platform: string): string {
  switch ((platform || '').toLowerCase()) {
    case 'android':
      return 'Android';
    case 'ios':
      return 'iOS';
    case 'macos':
      return 'macOS';
    case 'linux':
      return 'Linux';
    case 'windows':
      return 'Windows';
    case 'desktop':
      return 'Desktop';
    default:
      return platform || 'App';
  }
}

function formatTimestamp(raw?: string): string {
  if (!raw) {
    return 'Unknown';
  }
  const parsed = Date.parse(raw);
  if (Number.isNaN(parsed)) {
    return raw;
  }
  return new Intl.DateTimeFormat(undefined, {
    dateStyle: 'medium',
    timeStyle: 'short',
  }).format(new Date(parsed));
}

function parsePairedDeviceRows(data: unknown): PairedAppDeviceItem[] {
  if (!data || typeof data !== 'object') {
    return [];
  }
  const record = data as { rows?: unknown };
  if (!Array.isArray(record.rows)) {
    return [];
  }
  return record.rows.filter((row): row is PairedAppDeviceItem => {
    if (!row || typeof row !== 'object') {
      return false;
    }
    const r = row as Record<string, unknown>;
    return typeof r.id === 'string' && typeof r.platform === 'string';
  });
}

export function SessionsSettingsScreen({
  client,
  currentDeviceId = '',
  canLetBrowserIn = client.bridge.mode === 'web',
  browserLoginPendingActive = false,
  nodeTargets = [],
  onBeforeSignOutCurrent,
  onSignedOutCurrent,
  onOpenConnectPhone,
  onNotice,
}: SessionsSettingsScreenProps) {
  const [webSessions, setWebSessions] = useState<ActiveWebSessionItem[]>([]);
  const [pairedDevices, setPairedDevices] = useState<PairedAppDeviceItem[]>([]);
  const [loadingSessions, setLoadingSessions] = useState(true);
  const [loadingApps, setLoadingApps] = useState(true);
  const [sessionsError, setSessionsError] = useState<string | null>(null);
  const [appsError, setAppsError] = useState<string | null>(null);
  const [busyKey, setBusyKey] = useState<string | null>(null);
  const [renamingId, setRenamingId] = useState<string | null>(null);
  const [renameDraft, setRenameDraft] = useState('');
  const [grantingId, setGrantingId] = useState<string | null>(null);
  const [grantSelection, setGrantSelection] = useState<string[]>(['approvals']);
  const [letBrowserInOpen, setLetBrowserInOpen] = useState(false);

  const refreshSessions = useCallback(async () => {
    setLoadingSessions(true);
    setSessionsError(null);
    try {
      const list = await client.listWebSessions();
      setWebSessions(list);
    } catch (err) {
      const msg = err instanceof Error ? err.message : 'Failed to load active web sessions';
      setSessionsError(msg);
      onNotice?.({ kind: 'danger', text: msg });
    } finally {
      setLoadingSessions(false);
    }
  }, [client, onNotice]);

  const refreshPairedApps = useCallback(async () => {
    setLoadingApps(true);
    setAppsError(null);
    try {
      const res = await client.executeOperation('devices.list', { input: {} });
      setPairedDevices(parsePairedDeviceRows(res.data));
    } catch (err) {
      const msg = err instanceof Error ? err.message : 'Failed to load paired apps';
      setAppsError(msg);
    } finally {
      setLoadingApps(false);
    }
  }, [client]);

  const refreshAll = useCallback(async () => {
    await Promise.all([refreshSessions(), refreshPairedApps()]);
  }, [refreshPairedApps, refreshSessions]);

  useEffect(() => {
    void refreshAll();
  }, [refreshAll]);

  const computeNodeIds = useMemo(() => {
    return new Set(nodeTargets.filter(isComputeNodeTarget).map((n) => n.device_id));
  }, [nodeTargets]);

  const pairedApps = useMemo(() => {
    return pairedDevices.filter((dev) => {
      const platform = (dev.platform || '').trim().toLowerCase();
      if (platform === 'web') {
        return false;
      }
      if ((dev.status || '').trim().toLowerCase() === 'revoked') {
        return false;
      }
      return !computeNodeIds.has(dev.id);
    });
  }, [computeNodeIds, pairedDevices]);

  const otherSessionsCount = useMemo(
    () => webSessions.filter((s) => !s.is_current).length,
    [webSessions],
  );

  useEffect(() => {
    if (browserLoginPendingActive && letBrowserInOpen) {
      setLetBrowserInOpen(false);
    }
  }, [browserLoginPendingActive, letBrowserInOpen]);

  const handleSignOutSession = async (session: ActiveWebSessionItem) => {
    setBusyKey(`session:${session.session_id}`);
    try {
      if (session.is_current) {
        clearAllEncryptedDrafts();
        onBeforeSignOutCurrent?.();
      }
      await client.revokeWebSession(session.session_id);
      if (session.is_current) {
        client.bridge.setCsrfToken(null);
        clearAllEncryptedDrafts();
        onSignedOutCurrent?.();
        return;
      }
      setWebSessions((prev) => prev.filter((item) => item.session_id !== session.session_id));
      onNotice?.({
        kind: 'success',
        text: `Signed out ${session.browser_label || session.session_id}.`,
      });
    } catch (err) {
      onNotice?.({
        kind: 'danger',
        text: err instanceof Error ? err.message : 'Failed to sign out web session',
      });
    } finally {
      setBusyKey(null);
    }
  };

  const handleSignOutAllOther = async () => {
    setBusyKey('sign_out_others');
    try {
      const res = await client.revokeOtherWebSessions(false);
      const revokedSet = new Set(res.revoked_session_ids || []);
      setWebSessions((prev) => prev.filter((s) => s.is_current || !revokedSet.has(s.session_id)));
      onNotice?.({
        kind: 'success',
        text: `Signed out ${res.revoked_count} other web session(s).`,
      });
    } catch (err) {
      onNotice?.({
        kind: 'danger',
        text: err instanceof Error ? err.message : 'Failed to sign out other web sessions',
      });
    } finally {
      setBusyKey(null);
    }
  };

  const handleRevokePairedApp = async (app: PairedAppDeviceItem) => {
    if (app.id === currentDeviceId) {
      return;
    }
    setBusyKey(`app:${app.id}`);
    try {
      await client.executeOperation('devices.revoke', { input: { id: app.id } });
      setPairedDevices((prev) => prev.filter((d) => d.id !== app.id));
      onNotice?.({ kind: 'success', text: `Revoked ${app.name || app.id}.` });
    } catch (err) {
      onNotice?.({
        kind: 'danger',
        text: err instanceof Error ? err.message : 'Failed to revoke paired app',
      });
    } finally {
      setBusyKey(null);
    }
  };

  const handleRenamePairedApp = async (app: PairedAppDeviceItem) => {
    const nextName = renameDraft.trim();
    if (!nextName) return;
    setBusyKey(`rename:${app.id}`);
    try {
      await client.executeOperation('devices.rename', { input: { id: app.id, name: nextName } });
      setPairedDevices((prev) => prev.map((d) => (d.id === app.id ? { ...d, name: nextName } : d)));
      setRenamingId(null);
      setRenameDraft('');
      onNotice?.({ kind: 'success', text: `Renamed device to "${nextName}".` });
    } catch (err) {
      onNotice?.({
        kind: 'danger',
        text: err instanceof Error ? err.message : 'Failed to rename device',
      });
    } finally {
      setBusyKey(null);
    }
  };

  const handleGrantCapabilities = async (app: PairedAppDeviceItem) => {
    if (grantSelection.length === 0) return;
    setBusyKey(`grant:${app.id}`);
    try {
      await client.executeUnlockedOperation(
        'devices.grant',
        { id: app.id, capabilities: grantSelection.join(',') },
        { deviceId: currentDeviceId },
      );
      setGrantingId(null);
      onNotice?.({
        kind: 'success',
        text: `Requested capability grant (${grantSelection.join(', ')}) for ${app.name || app.id}.`,
      });
      await refreshPairedApps();
    } catch (err) {
      onNotice?.({
        kind: 'danger',
        text: err instanceof Error ? err.message : 'Failed to grant device capabilities',
      });
    } finally {
      setBusyKey(null);
    }
  };

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 16 }} data-testid="settings-sessions-screen">
      <div className="card" data-testid="active-web-sessions-card">
        <div className="card-header">
          <div>
            <h2 className="card-title">Active Web Sessions</h2>
            <p className="card-subtitle">
              Browsers currently signed into Aura Workspace. Signing out disconnects that browser immediately.
            </p>
          </div>
          <div className="row-actions">
            {canLetBrowserIn && (
              <button
                type="button"
                className="btn btn-primary btn-sm"
                onClick={() => setLetBrowserInOpen(true)}
                data-testid="let-another-browser-in-btn"
              >
                <ShieldLockIcon size={14} />
                <span>Let another browser in</span>
              </button>
            )}
            <button
              type="button"
              className="btn btn-sm"
              onClick={() => void refreshAll()}
              disabled={loadingSessions || loadingApps}
            >
              <RefreshIcon size={14} />
              <span>Refresh</span>
            </button>
            <button
              type="button"
              className="btn btn-danger btn-sm"
              disabled={otherSessionsCount === 0 || busyKey !== null}
              onClick={() => void handleSignOutAllOther()}
              data-testid="sign-out-other-sessions-btn"
            >
              <LogOutIcon size={14} />
              <span>Sign Out All Other Sessions</span>
            </button>
          </div>
        </div>

        {sessionsError && (
          <div className="banner banner-danger" role="alert">
            <span>{sessionsError}</span>
            <button type="button" className="btn btn-sm" onClick={() => void refreshSessions()}>
              Retry
            </button>
          </div>
        )}

        {!sessionsError && webSessions.length === 0 ? (
          <p className="card-subtitle">
            {loadingSessions ? 'Loading active web sessions...' : 'No active web sessions found.'}
          </p>
        ) : (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
            {webSessions.map((session) => {
              const methodBadge = formatLoginMethod(session.login_method);
              const rowBusy = busyKey === `session:${session.session_id}` || busyKey === 'sign_out_others';
              return (
                <div
                  key={session.session_id}
                  className="card card-compact"
                  data-testid={`web-session-row-${session.session_id}`}
                >
                  <div className="card-header">
                    <div className="row-actions" style={{ gap: 8 }}>
                      <GlobeIcon size={16} />
                      <strong>{session.browser_label || 'Web Browser'}</strong>
                      {session.is_current && (
                        <span className="badge badge-accent" data-testid="current-session-badge">
                          This Session
                        </span>
                      )}
                      <span className={`badge ${methodBadge.tone}`}>{methodBadge.label}</span>
                      <span className={`badge ${session.passkey_enrolled ? 'badge-success' : ''}`}>
                        {session.passkey_enrolled && <FingerprintIcon size={12} />}
                        <span>{session.passkey_enrolled ? 'Passkey' : 'No Passkey'}</span>
                      </span>
                    </div>

                    <button
                      type="button"
                      className="btn btn-sm"
                      disabled={rowBusy}
                      onClick={() => void handleSignOutSession(session)}
                      data-testid={`sign-out-session-${session.session_id}`}
                    >
                      <LogOutIcon size={14} />
                      <span>Sign Out</span>
                    </button>
                  </div>

                  <div className="row-actions" style={{ gap: 14 }}>
                    {session.client_ip_prefix && (
                      <span className="field-hint mono">Network: {session.client_ip_prefix}</span>
                    )}
                    <span className="field-hint">Last active: {formatTimestamp(session.last_seen_at)}</span>
                    <span className="field-hint">Expires: {formatTimestamp(session.expires_at)}</span>
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </div>

      <div className="card" data-testid="paired-apps-card">
        <div className="card-header">
          <div>
            <h2 className="card-title">Paired Mobile &amp; Desktop Apps</h2>
            <p className="card-subtitle">
              Companion apps linked to your Aura station. Compute and Mesh workstations are managed separately under
              Nodes.
            </p>
          </div>
          <div className="row-actions">
            {onOpenConnectPhone && (
              <button
                type="button"
                className="btn btn-sm"
                onClick={onOpenConnectPhone}
                data-testid="sessions-connect-phone-btn"
              >
                <SmartphoneIcon size={14} />
                <span>Connect a phone</span>
              </button>
            )}
            <MonitorSmartphoneIcon size={18} />
          </div>
        </div>

        {appsError && (
          <div className="banner banner-danger" role="alert">
            <span>{appsError}</span>
            <button type="button" className="btn btn-sm" onClick={() => void refreshPairedApps()}>
              Retry
            </button>
          </div>
        )}

        {!appsError && pairedApps.length === 0 ? (
          <p className="card-subtitle">
            {loadingApps ? 'Loading paired apps...' : 'No paired Mobile or Desktop companion apps.'}
          </p>
        ) : (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
            {pairedApps.map((app) => {
              const isCurrentDevice = Boolean(currentDeviceId && app.id === currentDeviceId);
              return (
                <div
                  key={app.id}
                  className="card card-compact"
                  data-testid={`paired-app-row-${app.id}`}
                >
                  <div className="card-header">
                    <div className="row-actions" style={{ gap: 8 }}>
                      <SmartphoneIcon size={16} />
                      <strong>{app.name || 'Paired App'}</strong>
                      <span className="badge">{formatPlatformLabel(app.platform)}</span>
                      <span className={`badge ${app.status === 'active' ? 'badge-success' : 'badge-warn'}`}>
                        {app.status === 'active' ? 'Active' : app.status}
                      </span>
                      {isCurrentDevice && <span className="badge badge-accent">This Device</span>}
                    </div>

                    <div className="row-actions">
                      <button
                        type="button"
                        className="btn btn-sm"
                        disabled={busyKey !== null}
                        onClick={() => {
                          setRenamingId(renamingId === app.id ? null : app.id);
                          setRenameDraft(app.name || '');
                        }}
                        data-testid={`rename-paired-app-${app.id}`}
                      >
                        Rename
                      </button>
                      <button
                        type="button"
                        className="btn btn-sm"
                        disabled={busyKey !== null}
                        onClick={() => setGrantingId(grantingId === app.id ? null : app.id)}
                        data-testid={`grant-paired-app-${app.id}`}
                      >
                        Grant Access
                      </button>
                      {!isCurrentDevice && (
                        <button
                          type="button"
                          className="btn btn-sm"
                          disabled={busyKey === `app:${app.id}`}
                          onClick={() => void handleRevokePairedApp(app)}
                          data-testid={`revoke-paired-app-${app.id}`}
                        >
                          <TrashIcon size={14} />
                          <span>Revoke</span>
                        </button>
                      )}
                    </div>
                  </div>

                  {renamingId === app.id && (
                    <div className="row-actions" style={{ marginTop: 6 }}>
                      <input
                        className="input input-sm"
                        aria-label={`New name for ${app.name || app.id}`}
                        value={renameDraft}
                        onChange={(e) => setRenameDraft(e.target.value)}
                        placeholder="Enter device display name"
                      />
                      <button
                        type="button"
                        className="btn btn-primary btn-sm"
                        disabled={busyKey !== null || !renameDraft.trim()}
                        onClick={() => void handleRenamePairedApp(app)}
                      >
                        Save Name
                      </button>
                    </div>
                  )}

                  {grantingId === app.id && (
                    <div className="row-actions" style={{ marginTop: 6, flexWrap: 'wrap' }}>
                      {(['chat', 'approvals', 'config_admin', 'voice'] as const).map((cap) => {
                        const checked = grantSelection.includes(cap);
                        return (
                          <button
                            key={cap}
                            type="button"
                            className={`btn btn-sm ${checked ? 'btn-primary' : ''}`}
                            aria-pressed={checked}
                            onClick={() =>
                              setGrantSelection((prev) =>
                                prev.includes(cap) ? prev.filter((c) => c !== cap) : [...prev, cap],
                              )
                            }
                          >
                            {cap.replace(/_/g, ' ')}
                          </button>
                        );
                      })}
                      <button
                        type="button"
                        className="btn btn-primary btn-sm"
                        disabled={busyKey !== null || grantSelection.length === 0}
                        onClick={() => void handleGrantCapabilities(app)}
                      >
                        Confirm Grant
                      </button>
                    </div>
                  )}

                  <div className="row-actions" style={{ gap: 14 }}>
                    <span className="field-hint">Last seen: {formatTimestamp(app.last_seen_at)}</span>
                    {app.capabilities && <span className="field-hint mono">Capabilities: {app.capabilities}</span>}
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </div>
      {letBrowserInOpen && (
        <LetAnotherBrowserInModal
          client={client}
          onClose={() => setLetBrowserInOpen(false)}
        />
      )}
    </div>
  );
}
