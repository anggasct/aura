import { useCallback, useEffect, useRef, useState } from 'react';
import { AuraApiError, type AuraWorkspaceClient } from '../../api/client';
import type {
  ConfigUnlockProof,
  HubFrame,
  SystemCapabilitiesResponse,
  SystemUpdateBackupItem,
  SystemUpdateCheckResponse,
  SystemUpdateCompletedPayload,
  SystemUpdatePhase,
  SystemUpdateProgressPayload,
  SystemUpdateStatusResponse,
} from '../../api/types';
import {
  AlertTriangleIcon,
  CheckCircleIcon,
  CopyIcon,
  DownloadIcon,
  FingerprintIcon,
  HistoryIcon,
  RefreshIcon,
  ServerNodeIcon,
  ShieldLockIcon,
} from '../../components/Icons';

interface ServerUpdatePanelProps {
  client: AuraWorkspaceClient;
  deviceId?: string;
  latestSystemUpdateFrame?: HubFrame | null;
  onOpenDesktopUpdates?: () => void;
}

const ACTIVE_PHASES = new Set<string>([
  'downloading',
  'verifying',
  'backing_up',
  'swapping',
  'restarting',
  'verifying_ready',
]);

const ORDERED_PHASES: ReadonlyArray<{ id: SystemUpdatePhase; label: string }> = [
  { id: 'downloading', label: 'Downloading release' },
  { id: 'verifying', label: 'Verifying cryptographic signature' },
  { id: 'backing_up', label: 'Backing up database & binary' },
  { id: 'swapping', label: 'Swapping server binary' },
  { id: 'restarting', label: 'Restarting Aura Server' },
  { id: 'verifying_ready', label: 'Verifying server health' },
];

function humanPhaseLabel(phase: SystemUpdatePhase): string {
  switch (phase) {
    case 'downloading':
      return 'Downloading verified release package…';
    case 'verifying':
      return 'Verifying release signature and integrity…';
    case 'backing_up':
      return 'Creating safety backup of database and binary…';
    case 'swapping':
      return 'Replacing server binary atomically…';
    case 'restarting':
      return 'Restarting Aura Server…';
    case 'verifying_ready':
      return 'Checking that the updated server started cleanly…';
    case 'succeeded':
      return 'Server update completed successfully.';
    case 'rolled_back':
      return 'Automatic rollback restored the previous server version.';
    case 'failed':
      return 'Server update did not complete.';
    default:
      return 'Ready';
  }
}

function defaultManualCommand(mode: string): string {
  if (mode === 'container') {
    return 'docker compose pull && docker compose up -d';
  }
  return 'aura update';
}

function buildRollbackItems(
  check: SystemUpdateCheckResponse | null,
  status: SystemUpdateStatusResponse | null,
): SystemUpdateBackupItem[] {
  if (check?.available_backups && check.available_backups.length > 0) {
    return check.available_backups;
  }
  const version = check?.rollback_target_version || status?.rollback_target_version;
  const sha256 = check?.rollback_target_sha256 || status?.rollback_target_sha256;
  if ((check?.rollback_available || status?.rollback_available) && version && sha256) {
    return [{ version, sha256 }];
  }
  return [];
}

export function ServerUpdatePanel({
  client,
  deviceId,
  latestSystemUpdateFrame,
  onOpenDesktopUpdates,
}: ServerUpdatePanelProps) {
  const [channel, setChannel] = useState<'stable' | 'preview'>('stable');
  const [loading, setLoading] = useState(true);
  const [checking, setChecking] = useState(false);
  const [capabilities, setCapabilities] = useState<SystemCapabilitiesResponse | null>(null);
  const [checkResult, setCheckResult] = useState<SystemUpdateCheckResponse | null>(null);
  const [jobStatus, setJobStatus] = useState<SystemUpdateStatusResponse | null>(null);
  const [ownerRestricted, setOwnerRestricted] = useState(false);
  const [errorMessage, setErrorMessage] = useState<string | null>(null);
  const [copiedCmd, setCopiedCmd] = useState(false);
  const [submittingAction, setSubmittingAction] = useState<'apply' | 'rollback' | null>(null);
  const [confirmTarget, setConfirmTarget] = useState<
    | { action: 'apply'; version: string; sha256: string; targetTag?: string; notes?: string }
    | { action: 'rollback'; version: string; sha256: string }
    | null
  >(null);
  const pollTimerRef = useRef<ReturnType<typeof setInterval> | null>(null);
  const copyTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  useEffect(() => {
    return () => {
      if (copyTimerRef.current !== null) {
        clearTimeout(copyTimerRef.current);
        copyTimerRef.current = null;
      }
    };
  }, []);

  const loadAll = useCallback(
    async (opts?: { refresh?: boolean; targetChannel?: 'stable' | 'preview' }) => {
      const activeChannel = opts?.targetChannel ?? channel;
      if (opts?.refresh) {
        setChecking(true);
      } else {
        setLoading(true);
      }
      setErrorMessage(null);
      setOwnerRestricted(false);

      let loadedCaps: SystemCapabilitiesResponse | null = null;
      try {
        loadedCaps = await client.getSystemCapabilities();
        setCapabilities(loadedCaps);
      } catch (err) {
        if (err instanceof AuraApiError && err.status === 403) {
          setOwnerRestricted(true);
        } else {
          setErrorMessage(err instanceof Error ? err.message : 'Unable to check server capabilities.');
        }
      }

      if (loadedCaps?.update_mode === 'desktop_sidecar') {
        setCheckResult(null);
        setLoading(false);
        setChecking(false);
        return;
      }

      try {
        const [checked, status] = await Promise.all([
          client.checkServerUpdate({ refresh: opts?.refresh, channel: activeChannel }),
          client.getServerUpdateStatus().catch(() => null),
        ]);
        setCheckResult(checked);
        if (status) {
          setJobStatus(status);
        }
      } catch (err) {
        if (err instanceof AuraApiError && (err.status === 403 || err.code === 'forbidden')) {
          setOwnerRestricted(true);
        } else {
          setErrorMessage(err instanceof Error ? err.message : 'Unable to check for server updates.');
        }
      } finally {
        setLoading(false);
        setChecking(false);
      }
    },
    [channel, client],
  );

  useEffect(() => {
    void loadAll({ targetChannel: channel });
  }, [channel, loadAll]);

  useEffect(() => {
    if (!latestSystemUpdateFrame) return;
    if (latestSystemUpdateFrame.type === 'system.update.progress') {
      const payload = latestSystemUpdateFrame.payload as unknown as SystemUpdateProgressPayload;
      if (!payload || typeof payload.state !== 'string') return;
      setJobStatus((prev) => ({
        job_id: payload.job_id || prev?.job_id,
        action: payload.action || prev?.action,
        state: payload.state,
        previous_version: payload.previous_version || prev?.previous_version,
        target_version: payload.target_version || prev?.target_version,
        progress_pct: typeof payload.progress_pct === 'number' ? payload.progress_pct : prev?.progress_pct ?? 0,
        rollback_available: prev?.rollback_available ?? false,
        rollback_target_version: prev?.rollback_target_version,
        rollback_target_sha256: prev?.rollback_target_sha256,
      }));
    } else if (latestSystemUpdateFrame.type === 'system.update.completed') {
      const payload = latestSystemUpdateFrame.payload as unknown as SystemUpdateCompletedPayload;
      if (!payload || typeof payload.state !== 'string') return;
      setJobStatus((prev) => ({
        job_id: payload.job_id || prev?.job_id,
        action: payload.action || prev?.action,
        state: payload.state,
        previous_version: payload.previous_version || prev?.previous_version,
        target_version: payload.current_version || prev?.target_version,
        progress_pct: 100,
        failure_code: payload.failure_code,
        failure_reason: payload.failure_reason,
        rollback_available: prev?.rollback_available ?? false,
        rollback_target_version: prev?.rollback_target_version,
        rollback_target_sha256: prev?.rollback_target_sha256,
      }));
      void loadAll({ targetChannel: channel });
    }
  }, [channel, latestSystemUpdateFrame, loadAll]);

  const isJobActive = Boolean(jobStatus && ACTIVE_PHASES.has(jobStatus.state));

  useEffect(() => {
    if (!isJobActive) {
      if (pollTimerRef.current !== null) {
        clearInterval(pollTimerRef.current);
        pollTimerRef.current = null;
      }
      return;
    }
    pollTimerRef.current = setInterval(() => {
      void client
        .getServerUpdateStatus()
        .then((next) => {
          setJobStatus(next);
          if (!ACTIVE_PHASES.has(next.state)) {
            void loadAll({ targetChannel: channel });
          }
        })
        .catch(() => undefined);
    }, 2000);
    return () => {
      if (pollTimerRef.current !== null) {
        clearInterval(pollTimerRef.current);
        pollTimerRef.current = null;
      }
    };
  }, [channel, client, isJobActive, loadAll]);

  const handleCopyCommand = async (cmd: string) => {
    try {
      await navigator.clipboard?.writeText(cmd);
      setCopiedCmd(true);
      if (copyTimerRef.current !== null) {
        clearTimeout(copyTimerRef.current);
      }
      copyTimerRef.current = setTimeout(() => {
        copyTimerRef.current = null;
        setCopiedCmd(false);
      }, 2000);
    } catch {
      setCopiedCmd(false);
    }
  };

  const handleExecuteConfirmedAction = async () => {
    if (!confirmTarget || submittingAction) return;
    setSubmittingAction(confirmTarget.action);
    setErrorMessage(null);
    try {
      const challenge = await client.createServerUpdateChallenge({
        action: confirmTarget.action,
        target_version: confirmTarget.version,
        sha256: confirmTarget.sha256,
      });
      const proof = (await client.bridge.signUnlockChallenge({
        domain: 'system_update',
        nonce: challenge.nonce,
        deviceId: challenge.device_id || deviceId || '',
        action: confirmTarget.action,
        targetVersion: challenge.target_version || confirmTarget.version,
        targetSha256: challenge.target_sha256 || confirmTarget.sha256,
        webauthnOptions: challenge.webauthn_options,
      })) as ConfigUnlockProof;

      const accepted =
        confirmTarget.action === 'apply'
          ? await client.applyServerUpdate({
              target_version: confirmTarget.version,
              target_tag: confirmTarget.targetTag,
              sha256: confirmTarget.sha256,
              channel,
              unlock_proof: proof,
            })
          : await client.rollbackServerUpdate({
              target_version: confirmTarget.version,
              sha256: confirmTarget.sha256,
              unlock_proof: proof,
            });

      setConfirmTarget(null);
      setJobStatus({
        job_id: accepted.job_id,
        action: accepted.action,
        state: accepted.state,
        previous_version: checkResult?.current_version || capabilities?.server_version,
        target_version: accepted.target_version,
        progress_pct: accepted.action === 'rollback' ? 40 : 10,
        started_at: accepted.started_at,
        rollback_available: checkResult?.rollback_available ?? false,
        rollback_target_version: checkResult?.rollback_target_version,
        rollback_target_sha256: checkResult?.rollback_target_sha256,
      });
    } catch (err) {
      setConfirmTarget(null);
      setErrorMessage(
        err instanceof Error ? err.message : 'Unable to start the server update. Please try again.',
      );
    } finally {
      setSubmittingAction(null);
    }
  };

  const handleJumpToDesktopUpdates = () => {
    if (onOpenDesktopUpdates) {
      onOpenDesktopUpdates();
      return;
    }
    const el = document.querySelector('[data-testid="desktop-update-panel"]');
    if (el && typeof el.scrollIntoView === 'function') {
      el.scrollIntoView({ behavior: 'smooth', block: 'center' });
    }
  };

  const isInitialLoading = loading && !capabilities && !checkResult;
  const hostingMode = checkResult?.update_mode || capabilities?.update_mode || 'unsupported';
  const isDesktopSidecar = hostingMode === 'desktop_sidecar';
  const canJumpToDesktopUpdates = Boolean(onOpenDesktopUpdates) || client.bridge.mode === 'tauri';
  const updateSupported = Boolean(
    hostingMode === 'systemd_binary' &&
      (checkResult?.update_supported ?? capabilities?.update_supported ?? false),
  );
  const currentVersion = checkResult?.current_version || capabilities?.server_version || 'Unknown';
  const latestVersion = checkResult?.latest_version || '';
  const updateAvailable = Boolean(checkResult?.update_available);
  const showUpToDate = Boolean(checkResult && !checkResult.update_available && !errorMessage);
  const rollbackItems = buildRollbackItems(checkResult, jobStatus);
  const manualCommand = defaultManualCommand(hostingMode);
  const activePhaseIndex = jobStatus
    ? ORDERED_PHASES.findIndex((p) => p.id === jobStatus.state)
    : -1;

  return (
    <section className="card" aria-label="Server Updates" data-testid="server-update-panel">
      <div className="card-header">
        <div>
          <div className="row-actions" style={{ gap: 8 }}>
            <ServerNodeIcon size={17} />
            <h2 className="card-title">Aura Server Updates</h2>
            <span className="badge badge-global mono" data-testid="server-current-version">
              {currentVersion}
            </span>
          </div>
          <p className="card-subtitle">
            Check for signed Aura Server releases, monitor update progress, or restore a previous server backup.
          </p>
        </div>

        {!ownerRestricted && !isDesktopSidecar && !isInitialLoading && (
          <div className="row-actions" style={{ gap: 8 }}>
            <div className="segmented" role="group" aria-label="Server update channel">
              <button
                type="button"
                className="segmented-btn"
                aria-pressed={channel === 'stable'}
                disabled={isJobActive || checking}
                onClick={() => setChannel('stable')}
              >
                Stable
              </button>
              <button
                type="button"
                className="segmented-btn"
                aria-pressed={channel === 'preview'}
                disabled={isJobActive || checking}
                onClick={() => setChannel('preview')}
              >
                Preview
              </button>
            </div>
            <button
              type="button"
              className="btn btn-sm"
              disabled={checking || loading || isJobActive}
              onClick={() => void loadAll({ refresh: true })}
              data-testid="server-update-check-btn"
            >
              <RefreshIcon size={14} />
              <span>{checking ? 'Checking…' : 'Check for Updates'}</span>
            </button>
          </div>
        )}
      </div>

      {isInitialLoading ? (
        <div className="banner" role="status" data-testid="server-update-loading">
          <span>Checking Aura Server status…</span>
        </div>
      ) : ownerRestricted ? (
        <div className="banner" role="status" data-testid="server-update-owner-only">
          <div className="row-actions" style={{ gap: 8 }}>
            <ShieldLockIcon size={16} />
            <span>Only the server owner can manage server updates. Ask the server owner to update Aura Server.</span>
          </div>
        </div>
      ) : (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
          {errorMessage && (
            <div className="banner banner-danger" role="alert" data-testid="server-update-error">
              <div className="row-actions" style={{ gap: 8 }}>
                <AlertTriangleIcon size={16} />
                <span>{errorMessage}</span>
              </div>
              <button type="button" className="btn btn-ghost btn-sm" onClick={() => setErrorMessage(null)}>
                Dismiss
              </button>
            </div>
          )}

          {jobStatus && jobStatus.state !== 'idle' && (
            <div
              className={`banner ${
                jobStatus.state === 'succeeded'
                  ? 'banner-success'
                  : jobStatus.state === 'rolled_back'
                    ? 'banner-warn'
                    : jobStatus.state === 'failed'
                      ? 'banner-danger'
                      : ''
              }`}
              role="status"
              aria-live="polite"
              data-testid="server-update-progress"
            >
              <div style={{ display: 'flex', flexDirection: 'column', gap: 8, width: '100%' }}>
                <div className="row-actions" style={{ justifyContent: 'space-between', width: '100%' }}>
                  <div className="row-actions" style={{ gap: 8 }}>
                    {jobStatus.state === 'succeeded' ? (
                      <CheckCircleIcon size={16} />
                    ) : jobStatus.state === 'failed' || jobStatus.state === 'rolled_back' ? (
                      <AlertTriangleIcon size={16} />
                    ) : (
                      <DownloadIcon size={16} />
                    )}
                    <strong>{humanPhaseLabel(jobStatus.state)}</strong>
                  </div>
                  {isJobActive && (
                    <span className="mono" style={{ fontSize: 12 }}>
                      {Math.min(100, Math.max(0, jobStatus.progress_pct))}%
                    </span>
                  )}
                </div>

                {isJobActive && (
                  <>
                    <div
                      className="update-progress-track"
                      role="progressbar"
                      aria-label="Server update progress"
                      aria-valuemin={0}
                      aria-valuemax={100}
                      aria-valuenow={Math.min(100, Math.max(0, jobStatus.progress_pct))}
                    >
                      <div
                        className="update-progress-fill"
                        style={{ width: `${Math.min(100, Math.max(5, jobStatus.progress_pct))}%` }}
                      />
                    </div>
                    <div className="row-actions" style={{ flexWrap: 'wrap', gap: 6 }}>
                      {ORDERED_PHASES.map((step, idx) => {
                        const completed = activePhaseIndex > idx;
                        const current = activePhaseIndex === idx;
                        return (
                          <span
                            key={step.id}
                            className={`badge ${current ? 'badge-accent' : completed ? 'badge-global' : ''}`}
                          >
                            {step.label}
                          </span>
                        );
                      })}
                    </div>
                  </>
                )}

                {jobStatus.failure_reason && (
                  <p style={{ margin: 0, fontSize: 13 }}>{jobStatus.failure_reason}</p>
                )}
              </div>
            </div>
          )}

          {hostingMode === 'desktop_sidecar' && (
            <div className="banner" role="status" data-testid="server-update-desktop-managed">
              <div className="row-actions" style={{ gap: 10 }}>
                <ShieldLockIcon size={16} />
                <div>
                  <strong>Managed by Aura Desktop</strong>
                  <div style={{ fontSize: 13, color: 'var(--ink-secondary)' }}>
                    {canJumpToDesktopUpdates
                      ? 'Your local Aura Server is bundled with Aura Desktop and stays in sync automatically through Desktop Updates.'
                      : 'Your local Aura Server is bundled with Aura Desktop. Open the Aura Desktop app on your computer and check Desktop Updates under Settings.'}
                  </div>
                </div>
              </div>
              {canJumpToDesktopUpdates && (
                <button
                  type="button"
                  className="btn btn-primary btn-sm"
                  onClick={handleJumpToDesktopUpdates}
                  data-testid="server-update-open-desktop-btn"
                >
                  <DownloadIcon size={14} />
                  <span>Open Aura Desktop Updates</span>
                </button>
              )}
            </div>
          )}

          {(hostingMode === 'container' || hostingMode === 'unsupported') && (
            <div
              style={{
                display: 'flex',
                flexDirection: 'column',
                gap: 10,
                padding: 14,
                borderRadius: 'var(--radius-md)',
                background: 'var(--bg-subtle)',
                border: '1px solid var(--border-subtle)',
              }}
              data-testid={
                hostingMode === 'container' ? 'server-update-container-guidance' : 'server-update-cli-guidance'
              }
            >
              <div className="row-actions" style={{ justifyContent: 'space-between', flexWrap: 'wrap', gap: 8 }}>
                <div className="row-actions" style={{ gap: 8 }}>
                  <strong>
                    {hostingMode === 'container'
                      ? 'Update your container image'
                      : 'Update from the server terminal'}
                  </strong>
                  {updateAvailable && latestVersion ? (
                    <span className="badge badge-accent mono" data-testid="server-update-readonly-badge">
                      Update available · {latestVersion}
                    </span>
                  ) : (
                    showUpToDate && (
                      <span className="badge badge-global">
                        <CheckCircleIcon size={12} />
                        <span>Up to date</span>
                      </span>
                    )
                  )}
                </div>
              </div>

              <p style={{ margin: 0, fontSize: 13, color: 'var(--ink-secondary)' }}>
                {hostingMode === 'container'
                  ? 'Because Aura Server runs inside a container, pull the latest image and recreate the container on your host:'
                  : 'Automatic in-app updates require a managed Linux background service. Run this command on your server host to update safely:'}
              </p>

              <div className="row-actions" style={{ justifyContent: 'space-between', gap: 8, flexWrap: 'wrap' }}>
                <code
                  className="mono"
                  style={{
                    fontSize: 12.5,
                    padding: '6px 10px',
                    borderRadius: 'var(--radius-sm)',
                    background: 'var(--bg-surface)',
                    border: '1px solid var(--border-subtle)',
                    flex: '1 1 auto',
                  }}
                  data-testid="server-update-manual-command"
                >
                  {manualCommand}
                </code>
                <button
                  type="button"
                  className="btn btn-sm"
                  onClick={() => void handleCopyCommand(manualCommand)}
                  data-testid="server-update-copy-cmd-btn"
                >
                  <CopyIcon size={14} />
                  <span>{copiedCmd ? 'Copied' : 'Copy Command'}</span>
                </button>
              </div>
            </div>
          )}

          {updateSupported && (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }} data-testid="server-update-managed-body">
              {updateAvailable && checkResult ? (
                <div
                  style={{
                    display: 'flex',
                    flexDirection: 'column',
                    gap: 10,
                    padding: 14,
                    borderRadius: 'var(--radius-md)',
                    background: 'var(--bg-subtle)',
                    border: '1px solid var(--border-subtle)',
                  }}
                  data-testid="server-update-available-card"
                >
                  <div className="row-actions" style={{ justifyContent: 'space-between', flexWrap: 'wrap', gap: 8 }}>
                    <div className="row-actions" style={{ gap: 8, flexWrap: 'wrap' }}>
                      <strong>New Server Version Available</strong>
                      <span className="badge badge-accent mono">{checkResult.latest_version}</span>
                      {checkResult.signature_verified && (
                        <span className="badge badge-global">
                          <ShieldLockIcon size={12} />
                          <span>Verified signature</span>
                        </span>
                      )}
                    </div>
                    <button
                      type="button"
                      className="btn btn-primary btn-sm"
                      disabled={isJobActive || submittingAction !== null || !checkResult.signature_verified}
                      onClick={() =>
                        setConfirmTarget({
                          action: 'apply',
                          version: checkResult.latest_version,
                          sha256: checkResult.sha256,
                          targetTag: checkResult.target_tag,
                          notes: checkResult.release_notes,
                        })
                      }
                      data-testid="server-update-now-btn"
                    >
                      <FingerprintIcon size={14} />
                      <span>Update Server Now</span>
                    </button>
                  </div>

                  {checkResult.release_notes.trim() !== '' && (
                    <div className="update-notes-box" aria-label="Server release notes">
                      {checkResult.release_notes}
                    </div>
                  )}

                  <p style={{ margin: 0, fontSize: 12.5, color: 'var(--ink-secondary)' }}>
                    Aura automatically backs up your database and current binary before restarting, and rolls back
                    automatically if the new server does not pass health verification.
                  </p>
                </div>
              ) : (
                showUpToDate && (
                  <div className="row-actions" style={{ gap: 8 }} data-testid="server-update-uptodate">
                    <CheckCircleIcon size={16} />
                    <span>Aura Server is up to date ({currentVersion}).</span>
                  </div>
                )
              )}

              {rollbackItems.length > 0 && (
                <div
                  style={{
                    display: 'flex',
                    flexDirection: 'column',
                    gap: 8,
                    paddingTop: 8,
                    borderTop: '1px solid var(--border-subtle)',
                  }}
                  data-testid="server-update-rollback-section"
                >
                  <div className="row-actions" style={{ gap: 6 }}>
                    <HistoryIcon size={15} />
                    <strong style={{ fontSize: 13.5 }}>Rollback to Previous Version</strong>
                  </div>
                  <p style={{ margin: 0, fontSize: 12.5, color: 'var(--ink-secondary)' }}>
                    Restore a verified backup of an earlier Aura Server version with a single confirmation.
                  </p>
                  {rollbackItems.map((backup) => (
                    <div
                      key={backup.sha256}
                      className="row-actions"
                      style={{
                        justifyContent: 'space-between',
                        padding: '10px 12px',
                        borderRadius: 'var(--radius-sm)',
                        background: 'var(--bg-subtle)',
                        border: '1px solid var(--border-subtle)',
                      }}
                    >
                      <div className="row-actions" style={{ gap: 8 }}>
                        <strong className="mono">{backup.version}</strong>
                        <span className="badge badge-global mono">{backup.sha256.slice(0, 12)}</span>
                      </div>
                      <button
                        type="button"
                        className="btn btn-sm"
                        disabled={isJobActive || submittingAction !== null}
                        onClick={() =>
                          setConfirmTarget({
                            action: 'rollback',
                            version: backup.version,
                            sha256: backup.sha256,
                          })
                        }
                        data-testid={`server-rollback-btn-${backup.version}`}
                      >
                        <HistoryIcon size={14} />
                        <span>Restore {backup.version}</span>
                      </button>
                    </div>
                  ))}
                </div>
              )}
            </div>
          )}
        </div>
      )}

      {confirmTarget && (
        <div
          className="modal-backdrop"
          role="dialog"
          aria-modal="true"
          aria-labelledby="server-update-confirm-title"
          data-testid="server-update-confirm-modal"
        >
          <div className="modal-panel">
            <div className="trusted-chrome-tag">
              <ShieldLockIcon size={14} />
              <span>Owner Hardware Verification Required</span>
            </div>

            <div>
              <h2 id="server-update-confirm-title" className="card-title">
                {confirmTarget.action === 'rollback'
                  ? `Restore Aura Server ${confirmTarget.version}`
                  : `Update Aura Server to ${confirmTarget.version}`}
              </h2>
              <p className="card-subtitle">
                {confirmTarget.action === 'rollback'
                  ? 'Confirm once with your passkey or device key to back up current state, restore the previous server binary, and restart.'
                  : 'Confirm once with your passkey or device key to verify the release signature, back up your database, update the server binary, and restart.'}
              </p>
            </div>

            {confirmTarget.action === 'apply' && confirmTarget.notes && confirmTarget.notes.trim() !== '' && (
              <div className="update-notes-box" aria-label="Release summary">
                {confirmTarget.notes}
              </div>
            )}

            <div className="row-actions" style={{ justifyContent: 'flex-end', gap: 8 }}>
              <button
                type="button"
                className="btn"
                disabled={submittingAction !== null}
                onClick={() => setConfirmTarget(null)}
              >
                Cancel
              </button>
              <button
                type="button"
                className="btn btn-primary"
                disabled={submittingAction !== null}
                onClick={() => void handleExecuteConfirmedAction()}
                data-testid="server-update-confirm-submit"
              >
                <FingerprintIcon size={15} />
                <span>
                  {submittingAction !== null
                    ? 'Verifying…'
                    : confirmTarget.action === 'rollback'
                      ? 'Confirm & Restore Server'
                      : 'Confirm & Update Server'}
                </span>
              </button>
            </div>
          </div>
        </div>
      )}
    </section>
  );
}
