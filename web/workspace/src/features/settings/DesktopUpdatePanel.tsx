import { useCallback, useEffect, useRef, useState } from 'react';
import {
  AlertTriangleIcon,
  CheckCircleIcon,
  DownloadIcon,
  RefreshIcon,
  ShieldLockIcon,
} from '../../components/Icons';
import type {
  DesktopUpdateChannel,
  DesktopUpdateProgressEvent,
  DesktopUpdateProgressPhase,
  DesktopVerifiedUpdate,
  RuntimeBridge,
} from '../../platform/bridge';

interface DesktopUpdatePanelProps {
  bridge: RuntimeBridge;
}

function formatByteCount(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) {
    return '0 B';
  }
  if (bytes < 1024) {
    return `${Math.round(bytes)} B`;
  }
  if (bytes < 1024 * 1024) {
    return `${(bytes / 1024).toFixed(1)} KB`;
  }
  return `${(bytes / (1024 * 1024)).toFixed(1)} MB`;
}

function phaseLabel(phase: DesktopUpdateProgressPhase): string {
  switch (phase) {
    case 'downloading':
      return 'Downloading signed update package…';
    case 'installing':
      return 'Verifying signature and installing update…';
    case 'stopping_sidecar':
      return 'Stopping local Aura sidecar cleanly…';
    case 'restarting':
      return 'Restarting Aura Desktop…';
  }
}

export function DesktopUpdatePanel({ bridge }: DesktopUpdatePanelProps) {
  const isDesktop = bridge.mode === 'tauri';
  const [channel, setChannel] = useState<DesktopUpdateChannel>('stable');
  const [checking, setChecking] = useState(false);
  const [hasChecked, setHasChecked] = useState(false);
  const [availableUpdate, setAvailableUpdate] = useState<DesktopVerifiedUpdate | null>(null);
  const [checkError, setCheckError] = useState<string | null>(null);
  const [modalOpen, setModalOpen] = useState(false);
  const [installing, setInstalling] = useState(false);
  const [installError, setInstallError] = useState<string | null>(null);
  const [progress, setProgress] = useState<DesktopUpdateProgressEvent | null>(null);
  const checkRequestIdRef = useRef(0);

  const runCheck = useCallback(
    async (targetChannel: DesktopUpdateChannel) => {
      if (!isDesktop) {
        return;
      }
      const requestId = ++checkRequestIdRef.current;
      setChecking(true);
      setCheckError(null);
      try {
        const res = await bridge.checkForUpdate(targetChannel);
        if (requestId !== checkRequestIdRef.current) {
          return;
        }
        if (!res.supported) {
          setAvailableUpdate(null);
          return;
        }
        setAvailableUpdate(res.update);
        setHasChecked(true);
      } catch (err) {
        if (requestId !== checkRequestIdRef.current) {
          return;
        }
        setAvailableUpdate(null);
        setCheckError(err instanceof Error ? err.message : 'Failed to check for updates');
      } finally {
        if (requestId === checkRequestIdRef.current) {
          setChecking(false);
        }
      }
    },
    [bridge, isDesktop],
  );

  useEffect(() => {
    if (!isDesktop) {
      return;
    }
    void runCheck(channel);
  }, [channel, isDesktop, runCheck]);

  useEffect(() => {
    if (!isDesktop) {
      return;
    }
    return bridge.onUpdateProgress((evt) => {
      setProgress(evt);
    });
  }, [bridge, isDesktop]);

  if (!isDesktop) {
    return null;
  }

  const handleChannelSelect = (nextChannel: DesktopUpdateChannel) => {
    if (installing || nextChannel === channel) {
      return;
    }
    checkRequestIdRef.current += 1;
    setAvailableUpdate(null);
    setModalOpen(false);
    setInstallError(null);
    setProgress(null);
    setChannel(nextChannel);
  };

  const handleConfirmInstall = async () => {
    if (!availableUpdate || installing) {
      return;
    }
    setInstalling(true);
    setInstallError(null);
    setProgress({
      downloaded_bytes: 0,
      total_bytes: null,
      phase: 'downloading',
    });
    try {
      const res = await bridge.installUpdate(channel);
      if (!res || !res.installed) {
        throw new Error('Desktop update installation was not completed');
      }
    } catch (err) {
      setInstalling(false);
      setProgress(null);
      setInstallError(err instanceof Error ? err.message : 'Update installation failed');
    }
  };

  const percent =
    progress && progress.total_bytes && progress.total_bytes > 0
      ? Math.min(100, Math.max(0, Math.round((progress.downloaded_bytes / progress.total_bytes) * 100)))
      : progress && progress.phase !== 'downloading'
        ? 100
        : null;

  return (
    <section
      className="update-section"
      aria-label="Desktop updates"
      data-testid="desktop-update-panel"
    >
      <div className="update-bar">
        <div className="row-actions">
          <DownloadIcon size={16} />
          <strong style={{ fontSize: 13.5 }}>Desktop Updates</strong>
          <div className="segmented" role="group" aria-label="Release channel">
            <button
              type="button"
              className="segmented-btn"
              aria-pressed={channel === 'stable'}
              disabled={installing}
              onClick={() => handleChannelSelect('stable')}
            >
              Stable
            </button>
            <button
              type="button"
              className="segmented-btn"
              aria-pressed={channel === 'preview'}
              disabled={installing}
              onClick={() => handleChannelSelect('preview')}
            >
              Preview
            </button>
          </div>
          {hasChecked && !availableUpdate && !checking && !checkError && (
            <span className="badge badge-global">
              <CheckCircleIcon size={12} />
              <span>Up to date</span>
            </span>
          )}
        </div>

        <button
          type="button"
          className="btn btn-sm"
          disabled={checking || installing}
          onClick={() => void runCheck(channel)}
        >
          <RefreshIcon size={14} />
          <span>{checking ? 'Checking…' : 'Check for Updates'}</span>
        </button>
      </div>

      {checkError && (
        <div className="banner banner-danger" role="alert" data-testid="desktop-update-error">
          <div className="row-actions">
            <AlertTriangleIcon size={16} />
            <span>{checkError}</span>
          </div>
          <button type="button" className="btn btn-ghost btn-sm" onClick={() => setCheckError(null)}>
            Dismiss
          </button>
        </div>
      )}

      {availableUpdate && (
        <div className="banner" role="status" aria-live="polite" data-testid="desktop-update-banner">
          <div className="row-actions">
            <DownloadIcon size={17} />
            <div>
              <strong>Update Available</strong>{' '}
              <span className="badge badge-accent mono">v{availableUpdate.version}</span>{' '}
              <span className="badge mono">{availableUpdate.channel}</span>{' '}
              {availableUpdate.verified && <span className="badge badge-global">Signed</span>}
            </div>
          </div>
          <button
            type="button"
            className="btn btn-primary btn-sm"
            onClick={() => {
              setInstallError(null);
              setModalOpen(true);
            }}
          >
            <ShieldLockIcon size={14} />
            <span>Review & Install</span>
          </button>
        </div>
      )}

      {modalOpen && availableUpdate && (
        <div
          className="modal-backdrop"
          role="dialog"
          aria-modal="true"
          aria-labelledby="desktop-update-modal-title"
          data-testid="desktop-update-modal"
        >
          <div className="modal-panel">
            <div className="trusted-chrome-tag">
              <ShieldLockIcon size={14} />
              <span>Signed Desktop Update · Minisign Ed25519</span>
            </div>

            <div>
              <h2 id="desktop-update-modal-title" className="card-title">
                Install Aura Desktop v{availableUpdate.version}
              </h2>
              <p className="card-subtitle">
                Channel: <code className="mono">{availableUpdate.channel}</code>
                {availableUpdate.pub_date ? ` · Published ${availableUpdate.pub_date}` : ''}
              </p>
            </div>

            <div className="update-notes-box" aria-label="Release notes">
              {availableUpdate.notes.trim() || 'Signed maintenance release verified against the pinned release key.'}
            </div>

            <p style={{ margin: 0, fontSize: 13, color: 'var(--ink-secondary)' }}>
              Confirming will download and verify the signed package, stop the local Aura sidecar cleanly,
              and restart Aura Desktop.
            </p>

            {progress && (
              <div className="update-progress-wrap" role="status" aria-live="polite">
                <div className="row-actions" style={{ justifyContent: 'space-between', width: '100%' }}>
                  <span style={{ fontSize: 13, fontWeight: 500 }}>{phaseLabel(progress.phase)}</span>
                  <span className="mono" style={{ fontSize: 12, fontVariantNumeric: 'tabular-nums' }}>
                    {progress.total_bytes && progress.total_bytes > 0
                      ? `${formatByteCount(progress.downloaded_bytes)} / ${formatByteCount(progress.total_bytes)} (${percent ?? 0}%)`
                      : `${formatByteCount(progress.downloaded_bytes)} downloaded`}
                  </span>
                </div>
                <div
                  className="update-progress-track"
                  role="progressbar"
                  aria-label="Update download progress"
                  aria-valuemin={0}
                  aria-valuemax={100}
                  aria-valuenow={percent ?? undefined}
                >
                  <div
                    className={`update-progress-fill${percent === null ? ' indeterminate' : ''}`}
                    style={percent !== null ? { width: `${percent}%` } : undefined}
                  />
                </div>
              </div>
            )}

            {installError && (
              <div className="banner banner-danger" role="alert">
                <span>{installError}</span>
              </div>
            )}

            <div className="row-actions" style={{ justifyContent: 'flex-end' }}>
              <button
                type="button"
                className="btn"
                disabled={installing}
                onClick={() => {
                  setModalOpen(false);
                  setInstallError(null);
                  setProgress(null);
                }}
              >
                Cancel
              </button>
              <button
                type="button"
                className="btn btn-primary"
                disabled={installing}
                onClick={() => void handleConfirmInstall()}
              >
                <DownloadIcon size={16} />
                <span>
                  {installing ? 'Installing…' : installError ? 'Retry Install' : 'Confirm & Install Update'}
                </span>
              </button>
            </div>
          </div>
        </div>
      )}
    </section>
  );
}
