import { useCallback, useEffect, useRef, useState, type FormEvent } from 'react';
import type { AuraWorkspaceClient } from '../../api/client';
import type { DesktopProfile } from '../../api/types';
import {
  ArrowRightLeftIcon,
  AuraBrandMark,
  RefreshIcon,
  ServerNodeIcon,
} from '../../components/Icons';
import { Skeleton } from '../../components/ui';
import { clearAuthNotice, formatRevokedNotice, readAuthNotice, sanitizeAuthError } from './returnUrl';

interface DesktopProfileConnectScreenProps {
  client: AuraWorkspaceClient;
  reason?: string | null;
  revoked?: boolean;
  autoRetry?: boolean;
  onConnected: () => Promise<void>;
}

const AUTO_RETRY_INTERVAL_MS = 5_000;

function normalizeAuraUrl(raw: string): string {
  return raw.trim().replace(/\/+$/, '');
}

function buildRemoteProfileId(baseUrl: string, existingIds: Set<string>): string {
  let slug = 'aura';
  try {
    const parsed = new URL(baseUrl);
    const cleaned = parsed.host
      .toLowerCase()
      .replace(/[^a-z0-9]+/g, '-')
      .replace(/^-+|-+$/g, '');
    if (cleaned) {
      slug = cleaned;
    }
  } catch {
    slug = 'aura';
  }
  const baseId = `remote-${slug}`.slice(0, 56).replace(/-+$/g, '');
  if (!existingIds.has(baseId)) {
    return baseId;
  }
  for (let suffix = 2; suffix <= 999; suffix += 1) {
    const candidate = `${baseId.slice(0, 58)}-${suffix}`;
    if (!existingIds.has(candidate)) {
      return candidate;
    }
  }
  return `remote-${Date.now().toString(36)}`;
}

function deriveRemoteProfileName(baseUrl: string): string {
  try {
    const parsed = new URL(baseUrl);
    if (parsed.host) {
      return `Remote · ${parsed.host}`;
    }
  } catch {
    return 'Remote Aura';
  }
  return 'Remote Aura';
}

function formatModeLabel(mode: string): string {
  switch ((mode || '').toLowerCase()) {
    case 'local':
      return 'This computer';
    case 'remote':
      return 'Remote';
    default:
      return mode || 'Aura';
  }
}

export function DesktopProfileConnectScreen({
  client,
  reason,
  revoked = false,
  autoRetry,
  onConnected,
}: DesktopProfileConnectScreenProps) {
  const [profiles, setProfiles] = useState<DesktopProfile[]>([]);
  const [loadingProfiles, setLoadingProfiles] = useState(true);
  const [busyProfileId, setBusyProfileId] = useState<string | null>(null);
  const [reconnecting, setReconnecting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const [pairOpen, setPairOpen] = useState(false);
  const [auraUrl, setAuraUrl] = useState('');
  const [setupCode, setSetupCode] = useState('');
  const [deviceName, setDeviceName] = useState('Aura Desktop');
  const [pairing, setPairing] = useState(false);
  const [pendingPair, setPendingPair] = useState<{ requestId: string; matchNumber: string } | null>(null);
  const pendingPairRef = useRef<{ requestId: string; matchNumber: string } | null>(null);
  const cancelledReqIdRef = useRef<string | null>(null);
  const unmountedRef = useRef(false);
  const autoRetryingRef = useRef(false);

  const storedRevocation = readAuthNotice();
  const isRevoked = revoked || storedRevocation?.kind === 'revoked';
  const effectiveAutoRetry = typeof autoRetry === 'boolean' ? autoRetry : Boolean(reason) && !isRevoked;
  const safeReason = reason ? sanitizeAuthError(reason, 'Could not reach your Aura. Try again or pick another Aura.') : null;
  const revocationText = isRevoked
    ? formatRevokedNotice(storedRevocation) || 'You were signed out from another device.'
    : null;

  const loadProfiles = useCallback(async () => {
    if (!client.bridge.listProfiles) {
      setProfiles([]);
      setLoadingProfiles(false);
      return;
    }
    setLoadingProfiles(true);
    try {
      const list = await client.bridge.listProfiles();
      setProfiles(list);
    } catch (err) {
      setError(sanitizeAuthError(err, 'Could not load your saved Auras.'));
    } finally {
      setLoadingProfiles(false);
    }
  }, [client]);

  useEffect(() => {
    void loadProfiles();
  }, [loadProfiles]);

  useEffect(() => {
    unmountedRef.current = false;
    return () => {
      unmountedRef.current = true;
      const active = pendingPairRef.current;
      if (active) {
        cancelledReqIdRef.current = active.requestId;
        pendingPairRef.current = null;
        if (client.bridge.pairRemoteStationCancel) {
          void client.bridge.pairRemoteStationCancel(active.requestId).catch(() => undefined);
        }
      }
    };
  }, [client]);

  useEffect(() => {
    if (isRevoked || pairOpen || pairing || busyProfileId !== null || !effectiveAutoRetry) {
      return;
    }
    const timer = setInterval(() => {
      if (autoRetryingRef.current || unmountedRef.current) {
        return;
      }
      autoRetryingRef.current = true;
      void client
        .getMe()
        .then(async () => {
          if (!unmountedRef.current) {
            clearAuthNotice();
            await onConnected();
          }
        })
        .catch(() => undefined)
        .finally(() => {
          autoRetryingRef.current = false;
        });
    }, AUTO_RETRY_INTERVAL_MS);
    return () => clearInterval(timer);
  }, [busyProfileId, client, effectiveAutoRetry, isRevoked, onConnected, pairOpen, pairing]);

  const handleSelectProfile = async (profileId: string) => {
    setError(null);
    setBusyProfileId(profileId);
    try {
      if (client.bridge.switchProfile) {
        await client.bridge.switchProfile(profileId);
      }
      clearAuthNotice();
      await onConnected();
    } catch (err) {
      setError(sanitizeAuthError(err, 'Could not switch to that Aura.'));
    } finally {
      setBusyProfileId(null);
    }
  };

  const handleReconnect = async () => {
    setError(null);
    setReconnecting(true);
    try {
      clearAuthNotice();
      await onConnected();
    } catch (err) {
      setError(sanitizeAuthError(err, 'Could not reach your Aura right now.'));
    } finally {
      setReconnecting(false);
    }
  };

  const handleCancelPairRemote = async () => {
    const active = pendingPairRef.current || pendingPair;
    if (active) {
      cancelledReqIdRef.current = active.requestId;
    }
    pendingPairRef.current = null;
    setPendingPair(null);
    setPairing(false);
    setError(null);
    if (active && client.bridge.pairRemoteStationCancel) {
      await client.bridge.pairRemoteStationCancel(active.requestId).catch(() => undefined);
    }
  };

  const handlePairRemote = async (event: FormEvent) => {
    event.preventDefault();
    if (!client.bridge.pairRemoteStation && !client.bridge.pairRemoteStationStart) {
      return;
    }
    const trimmedUrl = normalizeAuraUrl(auraUrl);
    const trimmedCode = setupCode.trim();
    const trimmedName = deviceName.trim() || 'Aura Desktop';
    if (!trimmedUrl || !trimmedCode) {
      return;
    }
    setError(null);
    pendingPairRef.current = null;
    cancelledReqIdRef.current = null;
    setPendingPair(null);
    setPairing(true);
    let activeRequestId: string | null = null;
    try {
      const existingRemote = profiles.find(
        (profile) =>
          profile.mode === 'remote' &&
          normalizeAuraUrl(profile.base_url).toLowerCase() === trimmedUrl.toLowerCase(),
      );
      const existingIds = new Set(profiles.map((profile) => profile.id));
      const targetProfileId = existingRemote?.id || buildRemoteProfileId(trimmedUrl, existingIds);
      const targetProfileName = existingRemote?.name || deriveRemoteProfileName(trimmedUrl);

      if (client.bridge.upsertProfile) {
        await client.bridge.upsertProfile({
          id: targetProfileId,
          name: targetProfileName,
          mode: 'remote',
          base_url: trimmedUrl,
        });
      }
      if (client.bridge.pairRemoteStationStart && client.bridge.pairRemoteStationWait) {
        const started = await client.bridge.pairRemoteStationStart({
          profile_id: targetProfileId,
          base_url: trimmedUrl,
          setup_code: trimmedCode,
          device_name: trimmedName,
        });
        activeRequestId = started.request_id;
        if (unmountedRef.current) {
          if (client.bridge.pairRemoteStationCancel) {
            void client.bridge.pairRemoteStationCancel(started.request_id).catch(() => undefined);
          }
          return;
        }
        const pending = { requestId: started.request_id, matchNumber: started.match_number };
        pendingPairRef.current = pending;
        setPendingPair(pending);
        await client.bridge.pairRemoteStationWait({
          request_id: started.request_id,
          poll_timeout_secs: 300,
          poll_interval_ms: 1000,
        });
      } else if (client.bridge.pairRemoteStation) {
        await client.bridge.pairRemoteStation({
          profile_id: targetProfileId,
          base_url: trimmedUrl,
          setup_code: trimmedCode,
          device_name: trimmedName,
        });
      }
      if (unmountedRef.current || (activeRequestId && cancelledReqIdRef.current === activeRequestId)) {
        return;
      }
      if (client.bridge.switchProfile) {
        await client.bridge.switchProfile(targetProfileId);
      }
      pendingPairRef.current = null;
      setPendingPair(null);
      setSetupCode('');
      setPairOpen(false);
      clearAuthNotice();
      await onConnected();
    } catch (err) {
      pendingPairRef.current = null;
      if (unmountedRef.current) {
        return;
      }
      setPendingPair(null);
      if (activeRequestId && cancelledReqIdRef.current === activeRequestId) {
        return;
      }
      setError(sanitizeAuthError(err, 'Could not connect to that Aura.'));
    } finally {
      if (!unmountedRef.current) {
        setPairing(false);
      }
    }
  };

  return (
    <div className="signin-shell">
      <div className="signin-card signin-card-wide" data-testid="desktop-profile-connect-screen">
        <div className="signin-header">
          <AuraBrandMark size={32} />
          <div>
            <h1 className="signin-title">{isRevoked ? 'Signed out from elsewhere' : 'Other Auras'}</h1>
            <p className="signin-subtitle">
              {isRevoked
                ? 'Choose another Aura below or connect this computer again.'
                : effectiveAutoRetry
                  ? 'Trying to reach your Aura automatically every 5 seconds.'
                  : 'Switch to another Aura or connect a new one.'}
            </p>
          </div>
        </div>

        {revocationText && (
          <div
            className="signin-banner signin-banner-warn"
            role="status"
            data-testid="desktop-revocation-banner"
          >
            <span>{revocationText}</span>
          </div>
        )}

        {!revocationText && safeReason && (
          <div className="signin-banner" role="status" data-testid="desktop-disconnect-reason">
            <span>{safeReason}</span>
          </div>
        )}

        {error && (
          <div className="signin-banner signin-banner-danger" role="alert">
            <span>{error}</span>
          </div>
        )}

        <section className="signin-stack" aria-label="Other Auras">
          <div className="signin-row">
            <h2 className="signin-section-title">Other Auras</h2>
            <button
              type="button"
              className="btn btn-ghost btn-sm"
              disabled={loadingProfiles || reconnecting || busyProfileId !== null}
              onClick={() => void loadProfiles()}
            >
              <RefreshIcon size={14} />
              <span>Refresh</span>
            </button>
          </div>

          {loadingProfiles ? (
            <Skeleton rows={3} showAvatar={false} label="Loading saved Auras" />
          ) : profiles.length === 0 ? (
            <span className="signin-stay-hint">No saved Auras yet. Connect one below.</span>
          ) : (
            <div className="signin-stack">
              {profiles.map((profile) => {
                const isBusy = busyProfileId === profile.id;
                return (
                  <div
                    key={profile.id}
                    className="signin-aura-row"
                    data-testid={`desktop-profile-row-${profile.id}`}
                  >
                    <div className="signin-aura-meta">
                      <div className="signin-row-tight">
                        <ServerNodeIcon size={14} />
                        <strong>{profile.name}</strong>
                        <span className="badge">{formatModeLabel(profile.mode)}</span>
                      </div>
                      <span className="signin-stay-hint mono">{profile.base_url}</span>
                    </div>
                    <button
                      type="button"
                      className="btn btn-primary btn-sm"
                      disabled={busyProfileId !== null || reconnecting || pairing}
                      data-testid={`switch-profile-btn-${profile.id}`}
                      onClick={() => void handleSelectProfile(profile.id)}
                    >
                      <ArrowRightLeftIcon size={14} />
                      <span>{isBusy ? 'Connecting…' : 'Switch Aura'}</span>
                    </button>
                  </div>
                );
              })}
            </div>
          )}
        </section>

        <div className="signin-footer">
          {client.bridge.pairRemoteStation || client.bridge.pairRemoteStationStart ? (
            <button
              type="button"
              className="btn btn-sm"
              disabled={pairing || reconnecting || busyProfileId !== null}
              onClick={() => setPairOpen((v) => !v)}
              data-testid="toggle-desktop-pair-btn"
            >
              <span>{pairOpen ? 'Hide' : 'Connect another Aura'}</span>
            </button>
          ) : (
            <span />
          )}
          <button
            type="button"
            className="btn btn-primary btn-sm"
            disabled={reconnecting || busyProfileId !== null || pairing}
            onClick={() => void handleReconnect()}
            data-testid="desktop-reconnect-btn"
          >
            <RefreshIcon size={14} />
            <span>{reconnecting ? 'Connecting…' : 'Try now'}</span>
          </button>
        </div>

        {pairOpen && (client.bridge.pairRemoteStation || client.bridge.pairRemoteStationStart) && (
          <form
            onSubmit={(e) => void handlePairRemote(e)}
            className="signin-stack"
            data-testid="desktop-pair-form"
          >
            {pendingPair && (
              <div className="signin-match-banner" data-testid="desktop-pair-match-banner">
                <span className="signin-stay-hint">Waiting for approval. Compare this number on your other device:</span>
                <strong className="signin-match-number" data-testid="desktop-pair-match-number">
                  {pendingPair.matchNumber}
                </strong>
                <span className="signin-stay-hint">The other device must show the same number.</span>
                <button
                  type="button"
                  className="btn btn-ghost btn-sm"
                  onClick={() => void handleCancelPairRemote()}
                >
                  Cancel
                </button>
              </div>
            )}
            <div className="field">
              <label className="field-label" htmlFor="desktop-pair-url">
                Aura address
              </label>
              <input
                id="desktop-pair-url"
                className="input mono"
                value={auraUrl}
                onChange={(e) => setAuraUrl(e.target.value)}
                placeholder="https://aura.example.com"
                disabled={pairing}
              />
            </div>
            <div className="field">
              <label className="field-label" htmlFor="desktop-pair-code">
                Connection code
              </label>
              <input
                id="desktop-pair-code"
                className="input mono"
                value={setupCode}
                onChange={(e) => setSetupCode(e.target.value)}
                placeholder="ABCD-1234"
                disabled={pairing}
              />
            </div>
            <div className="field">
              <label className="field-label" htmlFor="desktop-pair-name">
                Computer name
              </label>
              <input
                id="desktop-pair-name"
                className="input"
                value={deviceName}
                onChange={(e) => setDeviceName(e.target.value)}
                disabled={pairing}
              />
            </div>
            <div className="signin-row-end">
              <button
                type="submit"
                className="btn btn-primary btn-sm"
                disabled={pairing || !auraUrl.trim() || !setupCode.trim()}
              >
                <span>{pairing ? 'Connecting…' : 'Connect'}</span>
              </button>
            </div>
          </form>
        )}
      </div>
    </div>
  );
}
