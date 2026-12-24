import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import type { AuraWorkspaceClient } from '../../api/client';
import type {
  ConfigDocumentResponse,
  DesktopProfile,
  PairCodeResponse,
  PairTransportMode,
  RelayConnectionState,
  RelayStatusResponse,
} from '../../api/types';
import {
  AlertTriangleIcon,
  CheckCircleIcon,
  CopyIcon,
  GlobeIcon,
  QrCodeIcon,
  RefreshIcon,
  ShieldLockIcon,
  SmartphoneIcon,
  XIcon,
} from '../../components/Icons';
import { encodeQrMatrix } from '../../platform/qrcode';

export interface PublicRelayPreset {
  id: string;
  label: string;
  url: string;
}

interface RemoteAccessSettingsPanelProps {
  client: AuraWorkspaceClient;
  doc: ConfigDocumentResponse | null;
  publicRelayPresets?: PublicRelayPreset[];
  onApplyPatch: (
    patch: Record<string, unknown>,
    reason: string,
    onCommitted?: () => Promise<void>,
  ) => Promise<boolean>;
  onNotice?: (notice: { kind: 'success' | 'danger'; text: string } | null) => void;
}

type RelayMode = 'public' | 'custom';

const QR_QUIET_ZONE = 4;
const RECONNECT_POLL_INTERVAL_MS = 2500;

function readRelayConfig(doc: ConfigDocumentResponse | null): {
  enabled: boolean;
  url: string;
  allowedPublicRelay: boolean;
  publicBaseUrl: string;
} {
  const root = doc?.config;
  const channels =
    root && typeof root === 'object' && !Array.isArray(root)
      ? (root.channels as Record<string, unknown> | undefined)
      : undefined;
  const app =
    channels && typeof channels === 'object' && !Array.isArray(channels)
      ? (channels.app as Record<string, unknown> | undefined)
      : undefined;
  const relay =
    app && typeof app === 'object' && !Array.isArray(app)
      ? (app.relay as Record<string, unknown> | undefined)
      : undefined;

  return {
    enabled: relay?.enabled === true,
    url: typeof relay?.url === 'string' ? relay.url.trim() : '',
    allowedPublicRelay: relay?.allowed_public_relay !== false,
    publicBaseUrl: typeof app?.public_base_url === 'string' ? app.public_base_url.trim() : '',
  };
}

function isLoopbackAddress(raw: string): boolean {
  const trimmed = raw.trim();
  if (!trimmed) return false;
  try {
    const parsed = new URL(trimmed);
    const host = parsed.hostname.toLowerCase();
    return host === 'localhost' || host === '127.0.0.1' || host === '::1' || host === '[::1]' || host.startsWith('127.');
  } catch {
    return false;
  }
}

export function validateRelayUrl(raw: string): string | null {
  const trimmed = raw.trim();
  if (!trimmed) {
    return 'Enter a relay address starting with wss:// before turning on Mobile Access.';
  }
  let parsed: URL;
  try {
    parsed = new URL(trimmed);
  } catch {
    return 'Enter a valid encrypted WebSocket address, such as wss://relay.example.com.';
  }
  if (parsed.protocol !== 'wss:') {
    return 'Relay address must start with wss:// so connections stay encrypted in transit.';
  }
  if (!parsed.hostname) {
    return 'Enter a valid host name after wss://.';
  }
  if (parsed.username || parsed.password) {
    return 'Remove any username or password from the relay address.';
  }
  if (parsed.search || parsed.hash) {
    return 'Remove any query parameters or fragments from the relay address.';
  }
  return null;
}

function resolveDefaultPublicPresets(): PublicRelayPreset[] {
  const env = (import.meta as unknown as { env?: Record<string, string | undefined> }).env;
  const rawList = env?.VITE_AURA_PUBLIC_RELAY_PRESETS?.trim();
  if (rawList) {
    try {
      const parsed: unknown = JSON.parse(rawList);
      if (Array.isArray(parsed)) {
        const items = parsed.filter(
          (item): item is PublicRelayPreset =>
            Boolean(item) &&
            typeof item === 'object' &&
            typeof (item as PublicRelayPreset).id === 'string' &&
            typeof (item as PublicRelayPreset).label === 'string' &&
            typeof (item as PublicRelayPreset).url === 'string' &&
            validateRelayUrl((item as PublicRelayPreset).url) === null,
        );
        if (items.length > 0) {
          return items;
        }
      }
    } catch {
      return [];
    }
  }
  const single = env?.VITE_AURA_PUBLIC_RELAY_URL?.trim();
  if (single && validateRelayUrl(single) === null) {
    return [{ id: 'default', label: 'Aura Public Relay (Auto)', url: single }];
  }
  return [];
}

function statusPillMeta(status: RelayStatusResponse | null, configuredEnabled: boolean): {
  label: string;
  tone: string;
  state: RelayConnectionState;
} {
  const effectiveState: RelayConnectionState = status
    ? !status.enabled && status.state === 'disabled'
      ? 'disabled'
      : status.state
    : configuredEnabled
      ? 'reconnecting'
      : 'disabled';

  switch (effectiveState) {
    case 'connected':
      return { label: 'Connected · E2EE Verified', tone: 'badge-success', state: 'connected' };
    case 'reconnecting':
      return { label: 'Reconnecting…', tone: 'badge-warn', state: 'reconnecting' };
    case 'paused':
      return { label: 'Paused', tone: 'badge-warn', state: 'paused' };
    default:
      return { label: 'Off', tone: '', state: 'disabled' };
  }
}

function extractPairUriTargetUrl(uri?: string): string {
  if (!uri) return '';
  const queryStart = uri.indexOf('?');
  if (queryStart === -1) return '';
  try {
    const params = new URLSearchParams(uri.slice(queryStart + 1));
    return (params.get('url') || '').trim();
  } catch {
    return '';
  }
}

function transportBadgeMeta(mode?: PairTransportMode, uri?: string): { label: string; tone: string } {
  switch (mode) {
    case 'relay':
      return { label: 'End-to-End Encrypted Relay', tone: 'badge-success' };
    case 'hybrid':
      return { label: 'Direct HTTPS + Relay Fallback', tone: 'badge-accent' };
    default: {
      const targetUrl = extractPairUriTargetUrl(uri).toLowerCase();
      if (targetUrl.startsWith('http://')) {
        return { label: 'Local Network Only (Not Reachable Over Cellular)', tone: 'badge-warn' };
      }
      return { label: 'Direct HTTPS', tone: 'badge-global' };
    }
  }
}

function formatCountdown(expiresAt: string, nowMs: number): string {
  const expMs = Date.parse(expiresAt);
  if (Number.isNaN(expMs)) return '5:00';
  const remainingSec = Math.max(0, Math.floor((expMs - nowMs) / 1000));
  if (remainingSec <= 0) return 'Expired';
  const mins = Math.floor(remainingSec / 60);
  const secs = remainingSec % 60;
  return `${mins}:${String(secs).padStart(2, '0')}`;
}

function formatLastConnected(raw?: string): string | null {
  if (!raw) return null;
  const parsed = Date.parse(raw);
  if (Number.isNaN(parsed)) return null;
  return new Intl.DateTimeFormat(undefined, {
    dateStyle: 'medium',
    timeStyle: 'short',
  }).format(new Date(parsed));
}

export function RemoteAccessSettingsPanel({
  client,
  doc,
  publicRelayPresets,
  onApplyPatch,
  onNotice,
}: RemoteAccessSettingsPanelProps) {
  const presets = useMemo(
    () => (publicRelayPresets !== undefined ? publicRelayPresets : resolveDefaultPublicPresets()),
    [publicRelayPresets],
  );
  const savedConfig = useMemo(() => readRelayConfig(doc), [doc]);

  const [enabled, setEnabled] = useState(savedConfig.enabled);
  const [relayMode, setRelayMode] = useState<RelayMode>(savedConfig.allowedPublicRelay ? 'public' : 'custom');
  const [relayUrl, setRelayUrl] = useState(
    savedConfig.url || (savedConfig.allowedPublicRelay && presets[0]?.url ? presets[0].url : ''),
  );
  const [dirty, setDirty] = useState(false);
  const [validationError, setValidationError] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);

  const [relayStatus, setRelayStatus] = useState<RelayStatusResponse | null>(null);
  const [loadingStatus, setLoadingStatus] = useState(true);
  const [statusError, setStatusError] = useState<string | null>(null);
  const [busyControl, setBusyControl] = useState<'pause' | 'resume' | null>(null);

  const [activeProfile, setActiveProfile] = useState<DesktopProfile | null>(null);

  const [pairModalOpen, setPairModalOpen] = useState(false);
  const [issuingPair, setIssuingPair] = useState(false);
  const [pairResult, setPairResult] = useState<PairCodeResponse | null>(null);
  const [pairError, setPairError] = useState<string | null>(null);
  const [copiedCode, setCopiedCode] = useState(false);
  const [nowMs, setNowMs] = useState(() => Date.now());

  const mountedRef = useRef(true);
  const statusGenRef = useRef(0);
  const copyTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  const clearCopyTimer = useCallback(() => {
    if (copyTimerRef.current !== null) {
      clearTimeout(copyTimerRef.current);
      copyTimerRef.current = null;
    }
  }, []);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      clearCopyTimer();
    };
  }, [clearCopyTimer]);

  useEffect(() => {
    if (dirty) return;
    setEnabled(savedConfig.enabled);
    const nextMode: RelayMode = savedConfig.allowedPublicRelay ? 'public' : 'custom';
    setRelayMode(nextMode);
    setRelayUrl(savedConfig.url || (nextMode === 'public' && presets[0]?.url ? presets[0].url : ''));
    setValidationError(null);
  }, [dirty, doc?.active_revision, presets, savedConfig.allowedPublicRelay, savedConfig.enabled, savedConfig.url]);

  const refreshStatus = useCallback(async () => {
    const gen = ++statusGenRef.current;
    setLoadingStatus(true);
    setStatusError(null);
    try {
      const st = await client.getRelayStatus();
      if (!mountedRef.current || gen !== statusGenRef.current) return;
      setRelayStatus(st);
    } catch (err) {
      if (!mountedRef.current || gen !== statusGenRef.current) return;
      setStatusError(err instanceof Error ? err.message : 'Unable to check relay connection status.');
    } finally {
      if (mountedRef.current && gen === statusGenRef.current) {
        setLoadingStatus(false);
      }
    }
  }, [client]);

  useEffect(() => {
    void refreshStatus();
  }, [refreshStatus]);

  useEffect(() => {
    let cancelled = false;
    if (client.bridge.getActiveProfile) {
      void client.bridge
        .getActiveProfile()
        .then((prof) => {
          if (!cancelled) {
            setActiveProfile(prof);
          }
        })
        .catch(() => undefined);
    }
    return () => {
      cancelled = true;
    };
  }, [client]);

  useEffect(() => {
    if (!pairModalOpen || !pairResult) return;
    setNowMs(Date.now());
    const timer = setInterval(() => setNowMs(Date.now()), 1000);
    return () => clearInterval(timer);
  }, [pairModalOpen, pairResult]);

  const isLocalEngine = useMemo(() => {
    if (activeProfile) {
      return activeProfile.mode === 'local' || activeProfile.mode === 'hybrid';
    }
    if (client.bridge.mode === 'tauri') {
      return true;
    }
    return isLoopbackAddress(savedConfig.publicBaseUrl);
  }, [activeProfile, client.bridge.mode, savedConfig.publicBaseUrl]);

  const normalizedUrl = relayUrl.trim();
  const savedMode: RelayMode = savedConfig.allowedPublicRelay ? 'public' : 'custom';
  const effectiveSavedUrl =
    savedConfig.url || (savedMode === 'public' && presets[0]?.url ? presets[0].url : '');
  const hasUnsavedChanges =
    enabled !== savedConfig.enabled || relayMode !== savedMode || normalizedUrl !== effectiveSavedUrl;

  const pill = statusPillMeta(relayStatus, savedConfig.enabled);
  const activeClients = relayStatus?.active_clients ?? 0;
  const lastConnectedLabel = formatLastConnected(relayStatus?.last_connected_at);

  useEffect(() => {
    if (pill.state !== 'reconnecting') return;
    const timer = setInterval(() => {
      void refreshStatus();
    }, RECONNECT_POLL_INTERVAL_MS);
    return () => clearInterval(timer);
  }, [pill.state, refreshStatus]);

  const qrEncoded = useMemo(() => {
    if (!pairResult?.uri) return null;
    try {
      return encodeQrMatrix(pairResult.uri);
    } catch {
      return null;
    }
  }, [pairResult]);

  const handleSelectMode = (nextMode: RelayMode) => {
    setDirty(true);
    setRelayMode(nextMode);
    setValidationError(null);
    if (nextMode === 'public' && presets.length > 0 && !presets.some((p) => p.url === relayUrl.trim())) {
      setRelayUrl(presets[0].url);
    }
  };

  const handleSave = async () => {
    setValidationError(null);
    if (enabled) {
      const err = validateRelayUrl(relayUrl);
      if (err) {
        setValidationError(err);
        return;
      }
    } else if (normalizedUrl) {
      const err = validateRelayUrl(relayUrl);
      if (err) {
        setValidationError(err);
        return;
      }
    }

    const relayPatch: Record<string, unknown> = {
      enabled,
      allowed_public_relay: relayMode === 'public',
    };
    if (normalizedUrl || savedConfig.url) {
      relayPatch.url = normalizedUrl;
    }

    setSaving(true);
    try {
      const ok = await onApplyPatch(
        {
          channels: {
            app: {
              relay: relayPatch,
            },
          },
        },
        enabled ? 'Enable encrypted relay remote access' : 'Disable encrypted relay remote access',
      );
      if (ok) {
        setDirty(false);
        await refreshStatus();
      }
    } finally {
      setSaving(false);
    }
  };

  const handlePauseRelay = async () => {
    setBusyControl('pause');
    const gen = ++statusGenRef.current;
    try {
      const res = await client.disconnectRelay();
      if (!mountedRef.current || gen !== statusGenRef.current) return;
      setRelayStatus((prev) => ({
        enabled: prev?.enabled ?? true,
        state: res.state,
        relay_url: prev?.relay_url,
        route_id: prev?.route_id,
        active_clients: 0,
        last_connected_at: prev?.last_connected_at,
        last_error: '',
      }));
      onNotice?.({
        kind: 'success',
        text: 'Encrypted relay paused. Connected mobile sessions have been disconnected.',
      });
      await refreshStatus();
    } catch (err) {
      onNotice?.({
        kind: 'danger',
        text: err instanceof Error ? err.message : 'Unable to pause the encrypted relay.',
      });
    } finally {
      if (mountedRef.current) {
        setBusyControl(null);
      }
    }
  };

  const handleResumeRelay = async () => {
    setBusyControl('resume');
    const gen = ++statusGenRef.current;
    try {
      const res = await client.reconnectRelay();
      if (!mountedRef.current || gen !== statusGenRef.current) return;
      setRelayStatus((prev) => ({
        enabled: prev?.enabled ?? true,
        state: res.state,
        relay_url: prev?.relay_url,
        route_id: prev?.route_id,
        active_clients: prev?.active_clients ?? 0,
        last_connected_at: prev?.last_connected_at,
        last_error: '',
      }));
      onNotice?.({
        kind: 'success',
        text: 'Reconnecting encrypted relay…',
      });
      await refreshStatus();
    } catch (err) {
      onNotice?.({
        kind: 'danger',
        text: err instanceof Error ? err.message : 'Unable to resume the encrypted relay.',
      });
    } finally {
      if (mountedRef.current) {
        setBusyControl(null);
      }
    }
  };

  const generateMobilePairCode = async () => {
    setPairError(null);
    setIssuingPair(true);
    clearCopyTimer();
    setCopiedCode(false);
    try {
      const res = await client.issuePairCode({
        requested_role: 'companion',
        include_mesh: false,
      });
      setPairResult(res);
      setNowMs(Date.now());
    } catch (err) {
      setPairError(err instanceof Error ? err.message : 'Unable to generate a mobile pairing code.');
    } finally {
      setIssuingPair(false);
    }
  };

  const handleClosePairModal = () => {
    clearCopyTimer();
    setCopiedCode(false);
    setPairModalOpen(false);
  };

  const handleOpenPairMobile = () => {
    setPairModalOpen(true);
    setPairResult(null);
    void generateMobilePairCode();
  };

  const handleCopyCode = async (code: string) => {
    clearCopyTimer();
    try {
      await navigator.clipboard?.writeText(code);
      if (!mountedRef.current) return;
      setCopiedCode(true);
      copyTimerRef.current = setTimeout(() => {
        copyTimerRef.current = null;
        if (mountedRef.current) {
          setCopiedCode(false);
        }
      }, 2000);
    } catch {
      setCopiedCode(false);
    }
  };

  const countdown = pairResult ? formatCountdown(pairResult.expires_at, nowMs) : '';
  const transportBadge = transportBadgeMeta(pairResult?.transport_mode, pairResult?.uri);
  const canPause = Boolean(relayStatus?.enabled) && pill.state !== 'paused' && pill.state !== 'disabled';
  const canResume = Boolean(relayStatus?.enabled) && pill.state === 'paused';
  const pairMobileDisabledReason = hasUnsavedChanges
    ? 'Save your Remote Access changes before generating a new QR code.'
    : isLocalEngine && !savedConfig.enabled
      ? 'Turn on and save Mobile Access via Encrypted Relay below before pairing your phone.'
      : null;

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 16 }} data-testid="settings-remote-access-panel">
      <div className="card">
        <div className="card-header">
          <div style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
            <div className="row-actions" style={{ gap: 8, flexWrap: 'wrap' }}>
              <SmartphoneIcon size={18} />
              <h2 className="card-title">Mobile Access via Encrypted Relay</h2>
              <span
                className={`badge ${pill.tone}`}
                data-testid="remote-access-status-pill"
                data-relay-state={pill.state}
              >
                {pill.label}
              </span>
            </div>
            <p className="card-subtitle">
              Connect Aura Mobile from anywhere using end-to-end encryption. The relay cannot read your messages or
              files.
            </p>
          </div>

          <div className="row-actions" style={{ flexWrap: 'wrap' }}>
            <button
              type="button"
              className="btn btn-sm"
              disabled={loadingStatus || busyControl !== null}
              onClick={() => void refreshStatus()}
              data-testid="remote-access-refresh-btn"
            >
              <RefreshIcon size={14} />
              <span>Refresh</span>
            </button>
            {canPause && (
              <button
                type="button"
                className="btn btn-sm"
                disabled={busyControl !== null}
                onClick={() => void handlePauseRelay()}
                data-testid="remote-access-pause-btn"
              >
                <span>{busyControl === 'pause' ? 'Pausing…' : 'Pause Relay'}</span>
              </button>
            )}
            {canResume && (
              <button
                type="button"
                className="btn btn-primary btn-sm"
                disabled={busyControl !== null}
                onClick={() => void handleResumeRelay()}
                data-testid="remote-access-resume-btn"
              >
                <span>{busyControl === 'resume' ? 'Resuming…' : 'Resume Relay'}</span>
              </button>
            )}
            <button
              type="button"
              className="btn btn-primary btn-sm"
              disabled={pairMobileDisabledReason !== null}
              title={pairMobileDisabledReason ?? undefined}
              onClick={handleOpenPairMobile}
              data-testid="remote-access-pair-mobile-btn"
            >
              <QrCodeIcon size={14} />
              <span>Pair Mobile (QR Code)</span>
            </button>
          </div>
        </div>

        {pairMobileDisabledReason && (
          <p className="field-hint" style={{ margin: 0 }} data-testid="remote-access-pair-disabled-hint">
            {pairMobileDisabledReason}
          </p>
        )}

        {isLocalEngine && (
          <div className="banner" role="note" data-testid="remote-access-availability-notice">
            <div className="row-actions" style={{ gap: 8 }}>
              <AlertTriangleIcon size={16} />
              <span>
                Your computer must stay awake and online while you use Aura on your phone. For 24/7 availability, pair
                with a home server or VPS.
              </span>
            </div>
          </div>
        )}

        {statusError && (
          <div className="banner banner-danger" role="alert" data-testid="remote-access-status-error">
            <span>{statusError}</span>
            <button type="button" className="btn btn-sm" onClick={() => void refreshStatus()}>
              Retry
            </button>
          </div>
        )}

        {relayStatus?.last_error && pill.state !== 'connected' && pill.state !== 'disabled' && (
          <div className="banner banner-warn" role="status" data-testid="remote-access-last-error">
            <span>Connection issue: {relayStatus.last_error}</span>
          </div>
        )}

        <div className="grid-3">
          <div className="card card-compact">
            <span className="field-hint">Connection Status</span>
            <strong className="row-actions" style={{ gap: 6 }}>
              <ShieldLockIcon size={15} />
              <span>{pill.label}</span>
            </strong>
            <span className="field-hint">
              {lastConnectedLabel ? `Last connected ${lastConnectedLabel}` : 'Encrypted end-to-end'}
            </span>
          </div>

          <div className="card card-compact">
            <span className="field-hint">Connected Mobiles</span>
            <strong className="mono" data-testid="remote-access-active-clients">
              {activeClients} {activeClients === 1 ? 'connected mobile' : 'connected mobiles'}
            </strong>
            <span className="field-hint">Active live sessions through the relay</span>
          </div>

          <div className="card card-compact">
            <span className="field-hint">Relay Server</span>
            <strong className="row-actions" style={{ gap: 6, minWidth: 0 }}>
              <GlobeIcon size={15} />
              <span
                className="mono"
                style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}
                data-testid="remote-access-active-url"
              >
                {relayStatus?.relay_url || savedConfig.url || 'Not configured'}
              </span>
            </strong>
            <span className="field-hint">
              {savedConfig.allowedPublicRelay ? 'Aura Public Relay' : 'Custom Self-Hosted Relay'}
            </span>
          </div>
        </div>

        <div className="toggle-row" style={{ marginTop: 6 }}>
          <div style={{ display: 'flex', flexDirection: 'column', gap: 2 }}>
            <strong style={{ fontSize: 14 }}>Enable Mobile Access via Encrypted Relay</strong>
            <span className="field-hint">
              Allow your paired phone to reach this Aura device remotely. Applies immediately without restarting Aura.
            </span>
          </div>
          <button
            type="button"
            role="switch"
            aria-checked={enabled}
            aria-label="Mobile Access via Encrypted Relay"
            className="switch"
            data-testid="remote-access-toggle"
            onClick={() => {
              setDirty(true);
              setEnabled((prev) => {
                const next = !prev;
                if (next && relayMode === 'public' && presets.length > 0 && !presets.some((p) => p.url === relayUrl.trim())) {
                  setRelayUrl(presets[0].url);
                }
                return next;
              });
              setValidationError(null);
            }}
          >
            <span className="switch-thumb" />
          </button>
        </div>

        <div className="field" style={{ marginTop: 8 }}>
          <span className="field-label">Relay Server</span>
          <div className="segmented" role="group" aria-label="Relay server mode">
            <button
              type="button"
              className="segmented-btn"
              aria-pressed={relayMode === 'public'}
              data-testid="remote-access-mode-public"
              onClick={() => handleSelectMode('public')}
            >
              Aura Public Relay
            </button>
            <button
              type="button"
              className="segmented-btn"
              aria-pressed={relayMode === 'custom'}
              data-testid="remote-access-mode-custom"
              onClick={() => handleSelectMode('custom')}
            >
              Custom Self-Hosted Relay
            </button>
          </div>
        </div>

        {relayMode === 'public' && presets.length > 0 ? (
          <div className="field">
            <label className="field-label" htmlFor="remote-access-public-preset">
              Public Relay Region
            </label>
            <select
              id="remote-access-public-preset"
              className="input input-sm"
              value={relayUrl}
              onChange={(e) => {
                setDirty(true);
                setRelayUrl(e.target.value);
                setValidationError(null);
              }}
              data-testid="remote-access-public-preset-select"
            >
              {presets.map((preset) => (
                <option key={preset.id} value={preset.url}>
                  {preset.label} ({preset.url})
                </option>
              ))}
            </select>
            <span className="field-hint">
              End-to-end encrypted traffic passes through the relay as unreadable ciphertext.
            </span>
          </div>
        ) : (
          <div className="field">
            <label className="field-label" htmlFor="remote-access-relay-url">
              {relayMode === 'public' ? 'Public Relay Address' : 'Custom Self-Hosted Relay Address'}
            </label>
            <input
              id="remote-access-relay-url"
              type="url"
              className="input input-sm mono"
              placeholder="wss://relay.example.com"
              value={relayUrl}
              onChange={(e) => {
                setDirty(true);
                setRelayUrl(e.target.value);
                if (validationError) setValidationError(null);
              }}
              data-testid="remote-access-url-input"
            />
            <span className="field-hint">
              {relayMode === 'public'
                ? 'No default public relay address is pre-configured in this build yet. Enter a wss:// relay address or switch to Custom Self-Hosted Relay.'
                : 'Enter the encrypted wss:// address of your self-hosted Aura Relay server.'}
            </span>
          </div>
        )}

        {validationError && (
          <div className="banner banner-danger" role="alert" data-testid="remote-access-validation-error">
            <span>{validationError}</span>
          </div>
        )}

        <div className="row-actions" style={{ justifyContent: 'space-between', marginTop: 8, flexWrap: 'wrap' }}>
          <span className="field-hint">
            Changes apply immediately with a single confirmation — no restart required.
          </span>
          <button
            type="button"
            className="btn btn-primary btn-sm"
            disabled={saving || !doc || !hasUnsavedChanges}
            onClick={() => void handleSave()}
            data-testid="remote-access-save-btn"
          >
            <span>{saving ? 'Saving…' : 'Save Remote Access'}</span>
          </button>
        </div>
      </div>

      {pairModalOpen && (
        <div
          className="modal-backdrop"
          role="dialog"
          aria-modal="true"
          aria-labelledby="pair-mobile-modal-title"
          data-testid="pair-mobile-qr-modal"
        >
          <div className="modal-panel" style={{ maxWidth: 520 }}>
            <div className="card-header">
              <div className="row-actions" style={{ gap: 8 }}>
                <QrCodeIcon size={18} />
                <h2 id="pair-mobile-modal-title" className="card-title">
                  Pair Aura Mobile
                </h2>
              </div>
              <button
                type="button"
                className="btn btn-ghost btn-icon"
                aria-label="Close Pair Mobile Modal"
                onClick={handleClosePairModal}
              >
                <XIcon size={16} />
              </button>
            </div>

            <p className="card-subtitle">
              Open Aura Mobile on your phone, tap Pair Device, and scan this QR code. Then approve the connection once
              in your Inbox.
            </p>

            {pill.state === 'paused' && (
              <div className="banner banner-warn" role="status" data-testid="pair-mobile-paused-warning">
                <div className="row-actions" style={{ gap: 8 }}>
                  <AlertTriangleIcon size={16} />
                  <span>Encrypted relay is currently paused. Resume it so your phone can connect after scanning.</span>
                </div>
                <button
                  type="button"
                  className="btn btn-primary btn-sm"
                  disabled={busyControl !== null}
                  onClick={() => void handleResumeRelay()}
                  data-testid="pair-mobile-resume-btn"
                >
                  <span>{busyControl === 'resume' ? 'Resuming…' : 'Resume Relay'}</span>
                </button>
              </div>
            )}

            {pairError && (
              <div className="banner banner-danger" role="alert" data-testid="pair-mobile-error">
                <span>{pairError}</span>
                <button type="button" className="btn btn-sm" onClick={() => void generateMobilePairCode()}>
                  Retry
                </button>
              </div>
            )}

            {issuingPair && !pairResult && (
              <div className="card card-compact" style={{ alignItems: 'center', padding: 24 }}>
                <span className="field-hint">Generating encrypted pairing code…</span>
              </div>
            )}

            {pairResult && (
              <div className="pair-result-card" data-testid="pair-mobile-qr-content">
                <div className="pair-result-grid">
                  <div className="qr-preview-box" aria-label="Mobile pairing QR code">
                    {qrEncoded ? (
                      <svg
                        viewBox={`0 0 ${qrEncoded.size + QR_QUIET_ZONE * 2} ${qrEncoded.size + QR_QUIET_ZONE * 2}`}
                        width={148}
                        height={148}
                        shapeRendering="crispEdges"
                        data-testid="remote-access-pair-qr-svg"
                        data-qr-version={qrEncoded.version}
                        data-qr-size={qrEncoded.size}
                        data-pair-uri={pairResult.uri}
                      >
                        <rect
                          width={qrEncoded.size + QR_QUIET_ZONE * 2}
                          height={qrEncoded.size + QR_QUIET_ZONE * 2}
                          fill="#ffffff"
                        />
                        {qrEncoded.modules.map((row, r) =>
                          row.map((cell, c) =>
                            cell ? (
                              <rect
                                key={`${r}-${c}`}
                                x={c + QR_QUIET_ZONE}
                                y={r + QR_QUIET_ZONE}
                                width={1}
                                height={1}
                                fill="#111113"
                              />
                            ) : null,
                          ),
                        )}
                      </svg>
                    ) : (
                      <div
                        className="field-hint"
                        style={{ padding: 12, textAlign: 'center', maxWidth: 148 }}
                        data-testid="remote-access-pair-qr-fallback"
                      >
                        QR preview unavailable. Enter the One-Time Setup Code manually in Aura Mobile.
                      </div>
                    )}
                  </div>

                  <div style={{ display: 'flex', flexDirection: 'column', gap: 10, minWidth: 0 }}>
                    <div className="row-actions" style={{ flexWrap: 'wrap', gap: 6 }}>
                      <span
                        className={`badge ${transportBadge.tone}`}
                        data-testid="remote-access-pair-transport-badge"
                      >
                        <ShieldLockIcon size={12} />
                        <span>{transportBadge.label}</span>
                      </span>
                      <span
                        className={`badge mono ${countdown === 'Expired' ? 'badge-danger' : 'badge-warn'}`}
                        data-testid="remote-access-pair-countdown"
                      >
                        {countdown === 'Expired' ? 'Expired' : `Expires in ${countdown}`}
                      </span>
                    </div>

                    <div className="field">
                      <span className="field-label">One-Time Setup Code</span>
                      <div className="row-actions">
                        <code className="mono pair-code-value" data-testid="remote-access-pair-code">
                          {pairResult.code}
                        </code>
                        <button
                          type="button"
                          className="btn btn-sm"
                          onClick={() => void handleCopyCode(pairResult.code)}
                        >
                          {copiedCode ? <CheckCircleIcon size={14} /> : <CopyIcon size={14} />}
                          <span>{copiedCode ? 'Copied' : 'Copy'}</span>
                        </button>
                      </div>
                    </div>

                    {pairResult.relay_url && (
                      <div className="field">
                        <span className="field-label">Relay Server</span>
                        <code className="mono field-hint" style={{ wordBreak: 'break-all' }}>
                          {pairResult.relay_url}
                        </code>
                      </div>
                    )}
                  </div>
                </div>

                <div className="row-actions" style={{ justifyContent: 'space-between', marginTop: 4 }}>
                  <button
                    type="button"
                    className="btn btn-sm"
                    disabled={issuingPair}
                    onClick={() => void generateMobilePairCode()}
                  >
                    Generate New Code
                  </button>
                  <button
                    type="button"
                    className="btn btn-primary btn-sm"
                    onClick={handleClosePairModal}
                  >
                    Done
                  </button>
                </div>
              </div>
            )}
          </div>
        </div>
      )}
    </div>
  );
}
