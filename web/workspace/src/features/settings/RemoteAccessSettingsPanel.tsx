import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { AuraApiError, type AuraWorkspaceClient } from '../../api/client';
import {
  parseApprovalCardResponse,
  parseDevicePushChangedPayload,
  parsePairedDeviceRows,
  parsePushResultPayload,
} from '../../api/relayParsers';
import type {
  ApprovalCard,
  ApprovalResolveAction,
  ConfigDocumentResponse,
  HubFrame,
  PairCodeResponse,
  PairedAppDeviceItem,
  RelayCheckAddressResult,
  RelayConnectionState,
  RelayStatusResponse,
  UnlockProof,
} from '../../api/types';
import {
  AlertTriangleIcon,
  CheckCircleIcon,
  ClockBellIcon,
  CopyIcon,
  GlobeIcon,
  MonitorSmartphoneIcon,
  ShieldLockIcon,
  SmartphoneIcon,
  XIcon,
} from '../../components/Icons';
import { AttentionCard, Button, EmptyState, ListRow, LoadError, Skeleton } from '../../components/ui';
import { encodeQrMatrix } from '../../platform/qrcode';
import { computeRelayEnablePayloadSha256 } from '../../platform/relayDigest';

interface RemoteAccessSettingsPanelProps {
  client: AuraWorkspaceClient;
  doc: ConfigDocumentResponse | null;
  approvals?: ApprovalCard[];
  latestPushFrame?: HubFrame | null;
  onResolveApproval?: (card: ApprovalCard, action: ApprovalResolveAction) => Promise<void>;
  onApplyPatch: (
    patch: Record<string, unknown>,
    reason: string,
    onCommitted?: () => Promise<void>,
  ) => Promise<boolean>;
  onRefreshConfig?: () => Promise<void>;
  onNotice?: (notice: { kind: 'success' | 'danger'; text: string } | null) => void;
}

type PushTestPhase = 'waiting_phone' | 'sending' | 'arrived' | 'not_arrived' | 'off';

interface DevicePushTestState {
  phase: 'sending' | 'arrived' | 'not_arrived';
  deliveryId?: string;
  afterMs?: number;
}

type WizardStep =
  | 'overview'
  | 'device_limit'
  | 'step1_start'
  | 'step1_address'
  | 'step1_custom_relay'
  | 'step2_scan'
  | 'step3_approve'
  | 'step4_done';

type AddressCheckProblem =
  | { kind: 'no_answer'; host: string }
  | { kind: 'other_server'; host: string }
  | { kind: 'private'; host: string };

interface CachedEnableProof {
  key: string;
  proof: UnlockProof;
  expiresAtMs: number;
}

interface PendingOffWarning {
  action: 'turn_off' | 'switch_to_address' | 'switch_to_official' | 'switch_to_custom';
  affectedPhones: PairedAppDeviceItem[];
}

const MAX_ACTIVE_DEVICES = 16;
const QR_QUIET_ZONE = 4;
const RECONNECT_POLL_INTERVAL_MS = 2500;
const APPROVAL_POLL_INTERVAL_MS = 2000;
const ENABLE_PROOF_FALLBACK_TTL_MS = 55_000;
const PUSH_TEST_TIMEOUT_MS = 30_000;

function readAppConfig(doc: ConfigDocumentResponse | null): {
  relayEnabled: boolean;
  relayUrl: string;
  publicBaseUrl: string;
  phoneAddress: string;
  gatewayAllowed: boolean;
  configMode: string;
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
  const push =
    app && typeof app === 'object' && !Array.isArray(app)
      ? (app.push as Record<string, unknown> | undefined)
      : undefined;

  return {
    relayEnabled: relay?.enabled === true,
    relayUrl: typeof relay?.url === 'string' ? relay.url.trim() : '',
    publicBaseUrl: typeof app?.public_base_url === 'string' ? app.public_base_url.trim() : '',
    phoneAddress: typeof app?.phone_address === 'string' ? app.phone_address.trim() : '',
    gatewayAllowed: push?.gateway_allowed !== false,
    configMode: typeof doc?.config_mode === 'string' ? doc.config_mode : 'ui',
  };
}

function formatAfterMsCopy(afterMs?: number): string {
  if (typeof afterMs !== 'number' || !Number.isFinite(afterMs) || afterMs <= 0) {
    return 'Arrived just now';
  }
  const secs = Math.max(1, Math.round(afterMs / 1000));
  return secs === 1 ? '1 second after I sent it' : `${secs} seconds after I sent it`;
}

function isLoopbackHost(host: string): boolean {
  const lower = host.toLowerCase().replace(/\.+$/, '');
  return (
    lower === 'localhost' ||
    lower === '127.0.0.1' ||
    lower === '::1' ||
    lower === '[::1]' ||
    lower.startsWith('127.') ||
    lower.endsWith('.localhost')
  );
}

function isPublicHttpsAddress(raw: string): boolean {
  const trimmed = raw.trim();
  if (!trimmed) return false;
  try {
    const parsed = new URL(trimmed);
    return parsed.protocol === 'https:' && Boolean(parsed.hostname) && !isLoopbackHost(parsed.hostname);
  } catch {
    return false;
  }
}

export function validateRelayUrl(raw: string): string | null {
  const trimmed = raw.trim();
  if (!trimmed) {
    return 'Enter an address starting with wss:// before turning this on.';
  }
  let parsed: URL;
  try {
    parsed = new URL(trimmed);
  } catch {
    return 'Enter a valid encrypted WebSocket address, such as wss://relay.example.com.';
  }
  if (parsed.protocol !== 'wss:') {
    return 'The address must start with wss:// so connections stay encrypted.';
  }
  if (!parsed.hostname) {
    return 'Enter a valid host name after wss://.';
  }
  if (parsed.username || parsed.password) {
    return 'Remove any username or password from the address.';
  }
  if (parsed.search || parsed.hash) {
    return 'Remove any query parameters or fragments from the address.';
  }
  return null;
}

export function validateOwnPhoneAddress(raw: string): string | null {
  const trimmed = raw.trim();
  if (!trimmed) {
    return 'Enter an address starting with https://.';
  }
  let parsed: URL;
  try {
    parsed = new URL(trimmed);
  } catch {
    return 'Enter a valid address, such as https://aura.example.com.';
  }
  if (parsed.protocol !== 'https:') {
    return 'Your phone requires an address starting with https://.';
  }
  if (!parsed.hostname) {
    return 'Enter a valid host name after https://.';
  }
  if (parsed.username || parsed.password) {
    return 'Remove any username or password from the address.';
  }
  if (parsed.search || parsed.hash) {
    return 'Remove any query parameters or fragments from the address.';
  }
  return null;
}

function extractHostLabel(raw: string): string {
  try {
    return new URL(raw.trim()).host || raw.trim();
  } catch {
    return raw.trim();
  }
}

function isPhoneDevice(dev: PairedAppDeviceItem): boolean {
  const p = (dev.platform || '').trim().toLowerCase();
  return p === 'android' || p === 'ios';
}

function formatSinceTime(raw?: string): string | null {
  if (!raw) return null;
  const parsed = Date.parse(raw);
  if (Number.isNaN(parsed)) return null;
  return new Intl.DateTimeFormat(undefined, {
    dateStyle: 'medium',
    timeStyle: 'short',
  }).format(new Date(parsed));
}

function formatDeviceSubtitle(dev: PairedAppDeviceItem): string {
  const via = (dev.via || '').trim().toLowerCase();
  const seen = formatSinceTime(dev.last_seen_at);
  let reach = 'Connected';
  if (via === 'relay' || via === 'address') {
    reach = 'Connected from outside';
  } else if (via === 'local') {
    reach = 'Connected on home Wi-Fi';
  }
  return seen ? `${reach} · Last active ${seen}` : reach;
}

function formatAffectedNames(phones: PairedAppDeviceItem[]): string {
  const names = phones.map((p) => p.name.trim() || 'Phone');
  if (names.length === 0) return '';
  if (names.length === 1) return names[0];
  if (names.length === 2) return `${names[0]} and ${names[1]}`;
  return `${names.slice(0, -1).join(', ')}, and ${names[names.length - 1]}`;
}

function resolveEffectiveMode(
  status: RelayStatusResponse | null,
  cfg: ReturnType<typeof readAppConfig>,
): 'off' | 'official' | 'custom' | 'address' {
  const rawMode = (status?.mode || '').trim().toLowerCase();
  if (rawMode === 'official' || rawMode === 'custom' || rawMode === 'address' || rawMode === 'off') {
    return rawMode;
  }
  if (cfg.phoneAddress || isPublicHttpsAddress(cfg.publicBaseUrl)) {
    return 'address';
  }
  if (status?.enabled || cfg.relayEnabled) {
    const officialUrl = (status?.official_url || '').trim();
    const activeUrl = (status?.relay_url || cfg.relayUrl).trim();
    if (officialUrl && activeUrl && officialUrl.replace(/\/+$/, '') === activeUrl.replace(/\/+$/, '')) {
      return 'official';
    }
    return 'custom';
  }
  return 'off';
}

function resolveEffectiveRelayState(
  status: RelayStatusResponse | null,
  configuredEnabled: boolean,
): RelayConnectionState {
  if (status) {
    if (!status.enabled && status.state === 'disabled') {
      return 'disabled';
    }
    return status.state;
  }
  return configuredEnabled ? 'reconnecting' : 'disabled';
}

function buildConnectionSummary(params: {
  mode: 'off' | 'official' | 'custom' | 'address';
  relayState: RelayConnectionState;
  relayStatus: RelayStatusResponse | null;
}): { headline: string; detail?: string; tone: 'ok' | 'warn' | 'off' } {
  const { mode, relayState, relayStatus } = params;
  if (mode === 'off') {
    return {
      headline: 'Off',
      detail: 'Turn this on so your phone can reach Aura.',
      tone: 'off',
    };
  }
  if (mode === 'address') {
    if (relayStatus?.enabled && relayState === 'paused') {
      return {
        headline: 'On, through your own address',
        detail: 'Backup connection service is paused.',
        tone: 'warn',
      };
    }
    return {
      headline: 'On, through your own address',
      detail: relayStatus?.enabled ? 'With encrypted relay backup.' : undefined,
      tone: 'ok',
    };
  }
  const serviceName = mode === 'official' ? "Aura's connection service" : 'your custom relay';
  if (relayState === 'paused') {
    return {
      headline: "Paused. Your phones can't reach Aura.",
      tone: 'warn',
    };
  }
  if (relayState === 'connected') {
    return {
      headline: `On, through ${serviceName}`,
      tone: 'ok',
    };
  }
  if (relayStatus?.last_error) {
    const since = formatSinceTime(relayStatus.last_connected_at);
    return {
      headline: since ? `Service lost since ${since}` : `Can't reach ${serviceName}`,
      detail: 'Aura keeps trying to reconnect on its own.',
      tone: 'warn',
    };
  }
  return {
    headline: `Connecting to ${serviceName}…`,
    tone: 'warn',
  };
}

function computeRenewalDelayMs(expiresAt: string, nowMs: number): number {
  const expMs = Date.parse(expiresAt);
  if (!Number.isFinite(expMs)) {
    return 270_000;
  }
  const remaining = expMs - nowMs;
  if (remaining <= 5_000) {
    return Math.max(1_000, remaining - 500);
  }
  if (remaining <= 60_000) {
    return Math.max(1_000, Math.floor(remaining * 0.8));
  }
  return remaining - 30_000;
}

function buildFileConfigExample(params: {
  mode: 'official' | 'custom' | 'address';
  officialUrl?: string;
  customUrl?: string;
  phoneAddress?: string;
}): string {
  if (params.mode === 'address') {
    const addr = params.phoneAddress || 'https://phone.example.com';
    return `channels:\n  app:\n    phone_address: ${addr}`;
  }
  const url =
    params.mode === 'custom'
      ? params.customUrl || 'wss://relay.example.com'
      : params.officialUrl || '';
  if (url) {
    return `channels:\n  app:\n    relay:\n      enabled: true\n      url: ${url}`;
  }
  return `channels:\n  app:\n    relay:\n      enabled: true`;
}

function isAbortLikeError(err: unknown): boolean {
  if (err instanceof DOMException && err.name === 'AbortError') return true;
  if (err instanceof Error && (err.name === 'AbortError' || err.name === 'NotAllowedError')) {
    return true;
  }
  return false;
}

export function RemoteAccessSettingsPanel({
  client,
  doc,
  approvals,
  latestPushFrame = null,
  onResolveApproval,
  onApplyPatch,
  onRefreshConfig,
  onNotice,
}: RemoteAccessSettingsPanelProps) {
  const savedConfig = useMemo(() => readAppConfig(doc), [doc]);

  const [step, setStep] = useState<WizardStep>('overview');
  const [wizardReturnTarget, setWizardReturnTarget] = useState<'step2' | 'overview'>('step2');

  const [relayStatus, setRelayStatus] = useState<RelayStatusResponse | null>(null);
  const [loadingStatus, setLoadingStatus] = useState(true);
  const [statusError, setStatusError] = useState<string | null>(null);

  const [devices, setDevices] = useState<PairedAppDeviceItem[]>([]);
  const [loadingDevices, setLoadingDevices] = useState(true);
  const [devicesError, setDevicesError] = useState<string | null>(null);
  const [busyDeviceKey, setBusyDeviceKey] = useState<string | null>(null);
  const [renamingId, setRenamingId] = useState<string | null>(null);
  const [renameDraft, setRenameDraft] = useState('');

  const [busyControl, setBusyControl] = useState<'pause' | 'resume' | 'turn_off' | null>(null);
  const [pendingOffWarning, setPendingOffWarning] = useState<PendingOffWarning | null>(null);

  const [turningOn, setTurningOn] = useState(false);
  const [turnOnFailure, setTurnOnFailure] = useState<'unreachable' | null>(null);
  const [configLockedFile, setConfigLockedFile] = useState<string | null>(null);
  const [showYamlHelp, setShowYamlHelp] = useState(false);
  const [lastAttemptedMode, setLastAttemptedMode] = useState<'official' | 'custom' | 'address'>('official');

  const [ownAddressInput, setOwnAddressInput] = useState(savedConfig.phoneAddress || '');
  const [ownAddressError, setOwnAddressError] = useState<string | null>(null);
  const [checkingAddress, setCheckingAddress] = useState(false);
  const [addressProblem, setAddressProblem] = useState<AddressCheckProblem | null>(null);

  const [customRelayInput, setCustomRelayInput] = useState('');
  const [customRelayError, setCustomRelayError] = useState<string | null>(null);

  const [issuingPair, setIssuingPair] = useState(false);
  const [pairResult, setPairResult] = useState<PairCodeResponse | null>(null);
  const [pairError, setPairError] = useState<string | null>(null);
  const [copiedLink, setCopiedLink] = useState(false);
  const [showCopyFallback, setShowCopyFallback] = useState(false);

  const [activeApproval, setActiveApproval] = useState<ApprovalCard | null>(null);
  const [resolvingApproval, setResolvingApproval] = useState(false);
  const [approvalError, setApprovalError] = useState<string | null>(null);
  const [connectedDevice, setConnectedDevice] = useState<{ id: string; name: string; via: string } | null>(null);

  const [wizardPushPhase, setWizardPushPhase] = useState<PushTestPhase>('waiting_phone');
  const [wizardPushDeliveryId, setWizardPushDeliveryId] = useState<string | null>(null);
  const [wizardPushAfterMs, setWizardPushAfterMs] = useState<number | undefined>(undefined);
  const [devicePushTests, setDevicePushTests] = useState<Record<string, DevicePushTestState>>({});
  const [devicePushHints, setDevicePushHints] = useState<Record<string, string>>({});
  const [savingGatewayAllowed, setSavingGatewayAllowed] = useState(false);

  const [serverFingerprint, setServerFingerprint] = useState<string>('');
  const [detailsOpen, setDetailsOpen] = useState(false);

  const mountedRef = useRef(true);
  const statusGenRef = useRef(0);
  const shownCodeIdsRef = useRef<Set<string>>(new Set());
  const observedPropApprovalIdsRef = useRef<Set<string>>(new Set());
  const cachedEnableProofRef = useRef<CachedEnableProof | null>(null);
  const enableAbortRef = useRef<AbortController | null>(null);
  const copyTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const renewTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const pushTestTimersRef = useRef<Map<string, ReturnType<typeof setTimeout>>>(new Map());
  const settledPushResultsRef = useRef<Map<string, { deliveryId: string; phase: 'arrived' | 'not_arrived'; afterMs?: number }>>(new Map());
  const devicesRef = useRef<PairedAppDeviceItem[]>(devices);
  const lastHandledPushFrameRef = useRef<HubFrame | null>(null);
  const wizardAutoTestedRef = useRef<boolean>(false);

  useEffect(() => {
    devicesRef.current = devices;
  }, [devices]);

  const clearPushTestTimer = useCallback((deviceId: string) => {
    const existing = pushTestTimersRef.current.get(deviceId);
    if (existing !== undefined) {
      clearTimeout(existing);
      pushTestTimersRef.current.delete(deviceId);
    }
  }, []);

  const clearAllPushTestTimers = useCallback(() => {
    for (const timer of pushTestTimersRef.current.values()) {
      clearTimeout(timer);
    }
    pushTestTimersRef.current.clear();
  }, []);

  const clearCopyTimer = useCallback(() => {
    if (copyTimerRef.current !== null) {
      clearTimeout(copyTimerRef.current);
      copyTimerRef.current = null;
    }
  }, []);

  const clearRenewTimer = useCallback(() => {
    if (renewTimerRef.current !== null) {
      clearTimeout(renewTimerRef.current);
      renewTimerRef.current = null;
    }
  }, []);

  useEffect(() => {
    mountedRef.current = true;
    return () => {
      mountedRef.current = false;
      clearCopyTimer();
      clearRenewTimer();
      clearAllPushTestTimers();
      enableAbortRef.current?.abort();
    };
  }, [clearAllPushTestTimers, clearCopyTimer, clearRenewTimer]);

  const refreshStatus = useCallback(async () => {
    const gen = ++statusGenRef.current;
    setLoadingStatus(true);
    setStatusError(null);
    try {
      const st = await client.getRelayStatus();
      if (!mountedRef.current || gen !== statusGenRef.current) return st;
      setRelayStatus(st);
      return st;
    } catch (err) {
      if (!mountedRef.current || gen !== statusGenRef.current) return null;
      setStatusError(err instanceof Error ? err.message : 'Unable to check connection status.');
      return null;
    } finally {
      if (mountedRef.current && gen === statusGenRef.current) {
        setLoadingStatus(false);
      }
    }
  }, [client]);

  const refreshDevices = useCallback(async () => {
    setLoadingDevices(true);
    setDevicesError(null);
    try {
      const res = await client.executeOperation('devices.list', { input: {} });
      if (!mountedRef.current) return [];
      const rows = parsePairedDeviceRows(res.data);
      setDevices(rows);
      return rows;
    } catch (err) {
      if (!mountedRef.current) return [];
      setDevicesError(err instanceof Error ? err.message : 'Unable to load connected devices.');
      return [];
    } finally {
      if (mountedRef.current) {
        setLoadingDevices(false);
      }
    }
  }, [client]);

  useEffect(() => {
    void refreshStatus();
    void refreshDevices();
  }, [refreshDevices, refreshStatus]);

  useEffect(() => {
    if (!detailsOpen || serverFingerprint) return;
    let cancelled = false;
    const bytes = new Uint8Array(16);
    crypto.getRandomValues(bytes);
    const nonce = Array.from(bytes, (b) => b.toString(16).padStart(2, '0')).join('');
    void client
      .getIdentity(nonce)
      .then((proof) => {
        if (!cancelled && mountedRef.current && proof.fingerprint) {
          setServerFingerprint(proof.fingerprint);
        }
      })
      .catch(() => undefined);
    return () => {
      cancelled = true;
    };
  }, [client, detailsOpen, serverFingerprint]);

  const activeDevices = useMemo(
    () => devices.filter((d) => (d.status || '').trim().toLowerCase() !== 'revoked'),
    [devices],
  );
  const activePhones = useMemo(() => activeDevices.filter(isPhoneDevice), [activeDevices]);
  const otherDevices = useMemo(() => activeDevices.filter((d) => !isPhoneDevice(d)), [activeDevices]);

  const effectiveMode = useMemo(
    () => resolveEffectiveMode(relayStatus, savedConfig),
    [relayStatus, savedConfig],
  );
  const effectiveRelayState = useMemo(
    () => resolveEffectiveRelayState(relayStatus, savedConfig.relayEnabled),
    [relayStatus, savedConfig.relayEnabled],
  );
  const officialUrl = (relayStatus?.official_url || '').trim();
  const isPhoneReachable = useMemo(
    () =>
      Boolean(
        relayStatus?.enabled ||
          effectiveMode !== 'off' ||
          savedConfig.phoneAddress ||
          isPublicHttpsAddress(savedConfig.publicBaseUrl),
      ),
    [effectiveMode, relayStatus?.enabled, savedConfig.phoneAddress, savedConfig.publicBaseUrl],
  );

  useEffect(() => {
    if (effectiveRelayState !== 'reconnecting') return;
    const timer = setInterval(() => {
      void refreshStatus();
    }, RECONNECT_POLL_INTERVAL_MS);
    return () => clearInterval(timer);
  }, [effectiveRelayState, refreshStatus]);

  const issuePhonePairCode = useCallback(async () => {
    clearRenewTimer();
    setPairError(null);
    setIssuingPair(true);
    clearCopyTimer();
    setCopiedLink(false);
    setShowCopyFallback(false);

    try {
      const res = await client.issuePairCode({
        for: 'phone',
        requested_role: 'companion',
        include_mesh: false,
      });
      if (!mountedRef.current) return;
      if (res.code_id) {
        shownCodeIdsRef.current.add(res.code_id);
      }
      if (res.fingerprint && !serverFingerprint) {
        setServerFingerprint(res.fingerprint);
      }
      setPairResult(res);
      const delayMs = computeRenewalDelayMs(res.expires_at, Date.now());
      renewTimerRef.current = setTimeout(() => {
        if (mountedRef.current) {
          void issuePhonePairCode();
        }
      }, delayMs);
    } catch (err) {
      if (!mountedRef.current) return;
      if (err instanceof AuraApiError) {
        if (err.code === 'device_limit' || err.code === 'device_limit_reached') {
          setStep('device_limit');
          return;
        }
        if (err.code === 'phone_unreachable') {
          setStep('step1_start');
          return;
        }
      }
      setPairError(err instanceof Error ? err.message : 'Unable to create a pairing code.');
    } finally {
      if (mountedRef.current) {
        setIssuingPair(false);
      }
    }
  }, [clearCopyTimer, clearRenewTimer, client, serverFingerprint]);

  const enterStep2Scan = useCallback(async () => {
    if (activeDevices.length >= MAX_ACTIVE_DEVICES) {
      setStep('device_limit');
      return;
    }
    observedPropApprovalIdsRef.current.clear();
    setStep('step2_scan');
    setPairResult(null);
    setActiveApproval(null);
    setApprovalError(null);
    await issuePhonePairCode();
  }, [activeDevices.length, issuePhonePairCode]);

  const findMatchingApproval = useCallback(
    (cards: ApprovalCard[]): ApprovalCard | null => {
      for (const card of cards) {
        const isOpen = !card.state || card.state === 'pending' || card.state === 'opening';
        const codeId = card.pairing?.code_id;
        if (isOpen && codeId && shownCodeIdsRef.current.has(codeId)) {
          return card;
        }
      }
      return null;
    },
    [],
  );

  useEffect(() => {
    if (step !== 'step2_scan' || !approvals) return;
    const match = findMatchingApproval(approvals);
    if (match) {
      clearRenewTimer();
      observedPropApprovalIdsRef.current.add(match.token_id);
      setActiveApproval(match);
      setApprovalError(null);
      setStep('step3_approve');
    }
  }, [approvals, clearRenewTimer, findMatchingApproval, step]);

  useEffect(() => {
    if (step !== 'step3_approve' || !activeApproval || !approvals || resolvingApproval) return;
    const propMatch = approvals.find((c) => c.token_id === activeApproval.token_id);
    if (propMatch) {
      observedPropApprovalIdsRef.current.add(activeApproval.token_id);
      const isOpen = !propMatch.state || propMatch.state === 'pending' || propMatch.state === 'opening';
      if (!isOpen) {
        observedPropApprovalIdsRef.current.delete(activeApproval.token_id);
        setActiveApproval(null);
        void refreshDevices().then(() => {
          if (!mountedRef.current) return;
          setStep('overview');
        });
      }
      return;
    }
    if (observedPropApprovalIdsRef.current.has(activeApproval.token_id)) {
      observedPropApprovalIdsRef.current.delete(activeApproval.token_id);
      setActiveApproval(null);
      void refreshDevices().then(() => {
        if (!mountedRef.current) return;
        setStep('overview');
      });
    }
  }, [activeApproval, approvals, refreshDevices, resolvingApproval, step]);

  useEffect(() => {
    if (step !== 'step3_approve' || !activeApproval || resolvingApproval) return;
    const tokenId = activeApproval.token_id;
    if (approvals && observedPropApprovalIdsRef.current.has(tokenId)) return;

    let cancelled = false;
    const settleFromExternal = () => {
      if (cancelled || !mountedRef.current) return;
      observedPropApprovalIdsRef.current.delete(tokenId);
      setActiveApproval(null);
      void refreshDevices().then(() => {
        if (!mountedRef.current) return;
        setStep('overview');
      });
    };

    const checkApprovalStatus = async () => {
      try {
        const card = await client.getApproval(tokenId);
        if (cancelled || !mountedRef.current) return;
        const parsed = parseApprovalCardResponse(card);
        const isOpen = !parsed.state || parsed.state === 'pending' || parsed.state === 'opening';
        if (!isOpen) {
          settleFromExternal();
        }
      } catch (err) {
        if (err instanceof AuraApiError && (err.status === 404 || err.code === 'not_found')) {
          settleFromExternal();
        }
      }
    };

    const timer = setInterval(() => {
      void checkApprovalStatus();
    }, APPROVAL_POLL_INTERVAL_MS);
    return () => {
      cancelled = true;
      clearInterval(timer);
    };
  }, [activeApproval, approvals, client, refreshDevices, resolvingApproval, step]);

  useEffect(() => {
    if (step !== 'step2_scan') return;
    let cancelled = false;
    const poll = async () => {
      try {
        const list = await client.listApprovals();
        if (cancelled || !mountedRef.current) return;
        const parsedList = list.map((item) => parseApprovalCardResponse(item));
        const match = findMatchingApproval(parsedList);
        if (match) {
          clearRenewTimer();
          setActiveApproval(match);
          setApprovalError(null);
          setStep('step3_approve');
        }
      } catch {
        // Ignore transient poll failures while waiting
      }
    };
    const timer = setInterval(() => {
      void poll();
    }, APPROVAL_POLL_INTERVAL_MS);
    return () => {
      cancelled = true;
      clearInterval(timer);
    };
  }, [clearRenewTimer, client, findMatchingApproval, step]);

  const triggerPushTestForDevice = useCallback(
    async (deviceId: string, deviceName: string, options?: { isWizard?: boolean }) => {
      if (!deviceId) return;
      clearPushTestTimer(deviceId);
      const settledBeforeStart = settledPushResultsRef.current.get(deviceId);
      setDevicePushHints((prev) => {
        if (!(deviceId in prev)) return prev;
        const next = { ...prev };
        delete next[deviceId];
        return next;
      });
      setDevicePushTests((prev) => ({ ...prev, [deviceId]: { phase: 'sending' } }));
      if (options?.isWizard) {
        setWizardPushPhase('sending');
        setWizardPushDeliveryId(null);
        setWizardPushAfterMs(undefined);
      }
      try {
        const res = await client.sendPushTest(deviceId);
        if (!mountedRef.current) return;
        const deliveryId = res.delivery_id;
        const settledNow = settledPushResultsRef.current.get(deviceId);
        const alreadySettledForDelivery =
          Boolean(settledNow) &&
          settledNow !== settledBeforeStart &&
          (!deliveryId || !settledNow?.deliveryId || settledNow.deliveryId === deliveryId);
        if (alreadySettledForDelivery && settledNow) {
          setDevicePushTests((prev) => ({
            ...prev,
            [deviceId]: {
              phase: settledNow.phase,
              deliveryId: settledNow.deliveryId || deliveryId,
              afterMs: settledNow.afterMs,
            },
          }));
          if (options?.isWizard) {
            setWizardPushDeliveryId(deliveryId);
            setWizardPushPhase(settledNow.phase);
            setWizardPushAfterMs(settledNow.afterMs);
          }
          return;
        }
        setDevicePushTests((prev) => {
          const cur = prev[deviceId];
          if (
            cur &&
            cur.phase !== 'sending' &&
            (!deliveryId || !cur.deliveryId || cur.deliveryId === deliveryId)
          ) {
            return prev;
          }
          return {
            ...prev,
            [deviceId]: { phase: 'sending', deliveryId },
          };
        });
        if (options?.isWizard) {
          setWizardPushDeliveryId(deliveryId);
        }
        const timer = setTimeout(() => {
          pushTestTimersRef.current.delete(deviceId);
          if (!mountedRef.current) return;
          setDevicePushTests((prev) => {
            const cur = prev[deviceId];
            if (!cur || cur.phase !== 'sending') return prev;
            if (deliveryId && cur.deliveryId && cur.deliveryId !== deliveryId) return prev;
            return { ...prev, [deviceId]: { phase: 'not_arrived', deliveryId } };
          });
          if (options?.isWizard) {
            setWizardPushPhase((cur) => (cur === 'sending' ? 'not_arrived' : cur));
          }
        }, PUSH_TEST_TIMEOUT_MS);
        pushTestTimersRef.current.set(deviceId, timer);
      } catch (err) {
        if (!mountedRef.current) return;
        setDevicePushTests((prev) => ({
          ...prev,
          [deviceId]: { phase: 'not_arrived' },
        }));
        if (options?.isWizard) {
          setWizardPushPhase('not_arrived');
        }
        if (err instanceof AuraApiError && (err.status === 409 || err.code === 'push_not_available')) {
          setDevicePushHints((prev) => ({
            ...prev,
            [deviceId]: `Open Aura on ${deviceName || 'this phone'} and open Settings, Notifications to turn them back on.`,
          }));
        } else {
          onNotice?.({
            kind: 'danger',
            text: err instanceof Error ? err.message : 'Unable to send a test notification.',
          });
        }
      }
    },
    [clearPushTestTimer, client, onNotice],
  );

  useEffect(() => {
    if (!latestPushFrame || latestPushFrame === lastHandledPushFrameRef.current) return;
    lastHandledPushFrameRef.current = latestPushFrame;
    if (latestPushFrame.stream !== 'system') return;

    if (latestPushFrame.type === 'device.push.changed') {
      const payload = parseDevicePushChangedPayload(latestPushFrame.payload);
      if (!payload) return;
      const knownDevice = devicesRef.current.some((d) => d.id === payload.device_id);
      if (knownDevice) {
        setDevices((prev) =>
          prev.map((d) =>
            d.id === payload.device_id
              ? {
                  ...d,
                  push: {
                    state: payload.state,
                    ...(payload.provider ? { provider: payload.provider } : {}),
                    ...(payload.state === 'on' && d.push?.check_result
                      ? { checked_at: d.push.checked_at, check_result: d.push.check_result }
                      : {}),
                  },
                }
              : d,
          ),
        );
      } else {
        void refreshDevices();
      }
      if (payload.state !== 'on') {
        clearPushTestTimer(payload.device_id);
        setDevicePushTests((prev) => {
          if (!(payload.device_id in prev)) return prev;
          const next = { ...prev };
          delete next[payload.device_id];
          return next;
        });
      }
      if (step === 'step4_done' && connectedDevice) {
        const matchesWizard =
          !connectedDevice.id || connectedDevice.id === payload.device_id;
        if (matchesWizard) {
          if (!connectedDevice.id) {
            setConnectedDevice((prev) => (prev ? { ...prev, id: payload.device_id } : prev));
          }
          if (payload.state === 'on' && !wizardAutoTestedRef.current) {
            wizardAutoTestedRef.current = true;
            void triggerPushTestForDevice(payload.device_id, connectedDevice.name, { isWizard: true });
          } else if (payload.state === 'off') {
            setWizardPushPhase('off');
          } else if (payload.state === 'unreachable') {
            setWizardPushPhase('not_arrived');
          }
        }
      }
      return;
    }

    if (latestPushFrame.type === 'push.result') {
      const payload = parsePushResultPayload(latestPushFrame.payload);
      if (!payload) return;
      clearPushTestTimer(payload.device_id);
      const arrived = payload.result === 'arrived';
      const settledPhase: 'arrived' | 'not_arrived' = arrived ? 'arrived' : 'not_arrived';
      settledPushResultsRef.current.set(payload.device_id, {
        deliveryId: payload.delivery_id,
        phase: settledPhase,
        afterMs: payload.after_ms,
      });
      const nowIso = new Date().toISOString();
      setDevicePushTests((prev) => ({
        ...prev,
        [payload.device_id]: {
          phase: settledPhase,
          deliveryId: payload.delivery_id,
          afterMs: payload.after_ms,
        },
      }));
      setDevices((prev) =>
        prev.map((d) =>
          d.id === payload.device_id
            ? {
                ...d,
                push: {
                  state: d.push?.state || 'on',
                  ...(d.push?.provider ? { provider: d.push.provider } : {}),
                  checked_at: nowIso,
                  check_result: payload.result,
                },
              }
            : d,
        ),
      );
      if (
        step === 'step4_done' &&
        connectedDevice &&
        (!connectedDevice.id || connectedDevice.id === payload.device_id) &&
        (!wizardPushDeliveryId || !payload.delivery_id || wizardPushDeliveryId === payload.delivery_id)
      ) {
        setWizardPushPhase(arrived ? 'arrived' : 'not_arrived');
        setWizardPushAfterMs(payload.after_ms);
      }
    }
  }, [
    clearPushTestTimer,
    connectedDevice,
    latestPushFrame,
    refreshDevices,
    step,
    triggerPushTestForDevice,
    wizardPushDeliveryId,
  ]);

  const resetWizardState = useCallback(() => {
    clearRenewTimer();
    clearCopyTimer();
    enableAbortRef.current?.abort();
    enableAbortRef.current = null;
    shownCodeIdsRef.current.clear();
    observedPropApprovalIdsRef.current.clear();
    wizardAutoTestedRef.current = false;
    setPairResult(null);
    setPairError(null);
    setActiveApproval(null);
    setApprovalError(null);
    setConnectedDevice(null);
    setWizardPushPhase('waiting_phone');
    setWizardPushDeliveryId(null);
    setWizardPushAfterMs(undefined);
    setTurnOnFailure(null);
    setConfigLockedFile(null);
    setShowYamlHelp(false);
    setAddressProblem(null);
    setOwnAddressError(null);
    setCustomRelayError(null);
    setPendingOffWarning(null);
  }, [clearCopyTimer, clearRenewTimer]);

  const handleStartConnectPhone = async () => {
    resetWizardState();
    setWizardReturnTarget('step2');
    const latestDevices = await refreshDevices();
    const latestActive = latestDevices.filter(
      (d) => (d.status || '').trim().toLowerCase() !== 'revoked',
    );
    if (latestActive.length >= MAX_ACTIVE_DEVICES) {
      setStep('device_limit');
      return;
    }
    if (isPhoneReachable) {
      await enterStep2Scan();
      return;
    }
    setStep('step1_start');
  };

  const runEnableConnection = async (params: {
    mode: 'official' | 'custom' | 'address';
    url?: string;
    address?: string;
  }) => {
    const mode = params.mode;
    const url = (params.url ?? '').trim();
    const address = (params.address ?? '').trim();
    const baseRevision = doc?.active_revision ?? 0;

    setLastAttemptedMode(mode);
    setTurnOnFailure(null);
    setConfigLockedFile(null);
    setShowYamlHelp(false);
    setTurningOn(true);

    enableAbortRef.current?.abort();
    const controller = new AbortController();
    enableAbortRef.current = controller;

    try {
      const proofKey = JSON.stringify({ mode, url, address, baseRevision });
      const now = Date.now();
      let proof: UnlockProof;
      const cached = cachedEnableProofRef.current;
      if (cached && cached.key === proofKey && now < cached.expiresAtMs) {
        proof = cached.proof;
      } else {
        const payloadSHA = await computeRelayEnablePayloadSha256({ mode, url, address });
        if (controller.signal.aborted || !mountedRef.current) return;
        const ch = await client.issueChallenge('config_apply', baseRevision, payloadSHA);
        if (controller.signal.aborted || !mountedRef.current) return;
        proof = await client.bridge.signUnlockChallenge({
          domain: 'config',
          nonce: ch.nonce,
          deviceId: ch.device_id,
          baseRevision: ch.base_revision,
          payloadSha256: ch.payload_sha256,
          webauthnOptions: ch.webauthn_options,
        });
        const expMs = Date.parse(ch.expires_at);
        cachedEnableProofRef.current = {
          key: proofKey,
          proof,
          expiresAtMs: Number.isFinite(expMs) ? expMs - 2_000 : Date.now() + ENABLE_PROOF_FALLBACK_TTL_MS,
        };
      }

      if (controller.signal.aborted || !mountedRef.current) return;
      const nextStatus = await client.enableRelay(
        {
          mode,
          ...(url ? { url } : {}),
          ...(address ? { address } : {}),
          base_revision: baseRevision,
          unlock_proof: proof,
        },
        controller.signal,
      );
      if (controller.signal.aborted || !mountedRef.current) return;

      cachedEnableProofRef.current = null;
      setRelayStatus(nextStatus);
      await onRefreshConfig?.();
      await refreshStatus();

      if (wizardReturnTarget === 'overview') {
        resetWizardState();
        setStep('overview');
        onNotice?.({ kind: 'success', text: 'Connection updated.' });
      } else {
        await enterStep2Scan();
      }
    } catch (err) {
      if (controller.signal.aborted || !mountedRef.current) return;
      if (isAbortLikeError(err)) {
        return;
      }
      if (err instanceof AuraApiError) {
        if (err.status === 502 || err.code === 'relay_unreachable') {
          setTurnOnFailure('unreachable');
          return;
        }
        if (err.code === 'config_locked' || (err.status === 409 && typeof err.details?.file === 'string')) {
          cachedEnableProofRef.current = null;
          setConfigLockedFile(typeof err.details?.file === 'string' ? err.details.file : '');
          return;
        }
        if (err.code === 'config_revision_conflict') {
          cachedEnableProofRef.current = null;
          await onRefreshConfig?.();
          onNotice?.({
            kind: 'danger',
            text: 'Settings changed elsewhere. Please try again.',
          });
          return;
        }
      }
      cachedEnableProofRef.current = null;
      onNotice?.({
        kind: 'danger',
        text: err instanceof Error ? err.message : "Couldn't turn this on right now.",
      });
    } finally {
      if (enableAbortRef.current === controller) {
        enableAbortRef.current = null;
      }
      if (mountedRef.current) {
        setTurningOn(false);
      }
    }
  };

  const handleCancelTurnOn = () => {
    enableAbortRef.current?.abort();
    enableAbortRef.current = null;
    setTurningOn(false);
  };

  const handleCheckAndUseOwnAddress = async () => {
    const trimmed = ownAddressInput.trim();
    const validationErr = validateOwnPhoneAddress(trimmed);
    if (validationErr) {
      setOwnAddressError(validationErr);
      return;
    }
    setOwnAddressError(null);
    setAddressProblem(null);
    setCheckingAddress(true);
    try {
      const res = await client.checkRelayAddress(trimmed);
      if (!mountedRef.current) return;
      const result = res.result as RelayCheckAddressResult;
      const host = extractHostLabel(trimmed);
      if (result === 'ok') {
        await runEnableConnection({ mode: 'address', address: trimmed });
        return;
      }
      if (result === 'other_server') {
        setAddressProblem({ kind: 'other_server', host });
        return;
      }
      if (result === 'private') {
        setAddressProblem({ kind: 'private', host });
        return;
      }
      setAddressProblem({ kind: 'no_answer', host });
    } catch (err) {
      if (!mountedRef.current) return;
      setOwnAddressError(err instanceof Error ? err.message : 'Unable to check that address right now.');
    } finally {
      if (mountedRef.current) {
        setCheckingAddress(false);
      }
    }
  };

  const handleSubmitCustomRelay = async () => {
    const trimmed = customRelayInput.trim();
    const validationErr = validateRelayUrl(trimmed);
    if (validationErr) {
      setCustomRelayError(validationErr);
      return;
    }
    setCustomRelayError(null);
    await runEnableConnection({ mode: 'custom', url: trimmed });
  };

  const resolvePairingApproval = async (card: ApprovalCard, action: 'approve' | 'reject') => {
    setApprovalError(null);
    setResolvingApproval(true);
    try {
      if (onResolveApproval) {
        await onResolveApproval(card, action);
      } else {
        let unlockProof: UnlockProof | undefined;
        if (action === 'approve' && card.unlock_required) {
          const ch = await client.challengeApproval(card.token_id, 'approve');
          unlockProof = await client.bridge.signUnlockChallenge({
            domain: 'approval',
            nonce: ch.nonce,
            deviceId: ch.device_id,
            tokenId: card.token_id,
            action: 'approve',
            argumentsDigest: ch.arguments_digest,
            previewDigest: ch.preview_digest,
            webauthnOptions: ch.webauthn_options,
          });
        }
        await client.resolveApproval(card.token_id, {
          action,
          arguments_digest: card.arguments_digest,
          preview_digest: card.preview_digest,
          ...(unlockProof ? { unlock_proof: unlockProof } : {}),
        });
      }

      if (!mountedRef.current) return;
      if (action === 'approve') {
        const beforeIds = new Set(devices.map((d) => d.id));
        const pairing = card.pairing;
        const deviceName = pairing?.device_name || 'Phone';
        shownCodeIdsRef.current.clear();
        setActiveApproval(null);
        const refreshed = await refreshDevices();
        if (!mountedRef.current) return;
        const newlyAdded =
          refreshed.find((d) => !beforeIds.has(d.id) && isPhoneDevice(d)) ||
          refreshed.find((d) => !beforeIds.has(d.id)) ||
          refreshed.find((d) => isPhoneDevice(d) && d.name === deviceName);
        const targetId = newlyAdded?.id || '';
        wizardAutoTestedRef.current = false;
        setConnectedDevice({
          id: targetId,
          name: deviceName,
          via: pairing?.via || (effectiveMode === 'address' ? 'address' : effectiveMode === 'off' ? 'local' : 'relay'),
        });
        if (newlyAdded?.push?.state === 'on' && newlyAdded.push.check_result === 'arrived') {
          wizardAutoTestedRef.current = true;
          setWizardPushPhase('arrived');
        } else if (newlyAdded?.push?.state === 'on' && targetId) {
          wizardAutoTestedRef.current = true;
          setWizardPushPhase('sending');
          void triggerPushTestForDevice(targetId, deviceName, { isWizard: true });
        } else {
          setWizardPushPhase('waiting_phone');
        }
        setStep('step4_done');
      } else {
        if (card.pairing?.code_id) {
          shownCodeIdsRef.current.delete(card.pairing.code_id);
        }
        setActiveApproval(null);
        await enterStep2Scan();
      }
    } catch (err) {
      if (!mountedRef.current) return;
      setApprovalError(err instanceof Error ? err.message : 'Unable to finish that request.');
    } finally {
      if (mountedRef.current) {
        setResolvingApproval(false);
      }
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
        mode: prev?.mode,
        official_url: prev?.official_url,
        state: res.state,
        relay_url: prev?.relay_url,
        route_id: prev?.route_id,
        active_clients: 0,
        last_connected_at: prev?.last_connected_at,
        last_error: '',
      }));
      await refreshStatus();
    } catch (err) {
      onNotice?.({
        kind: 'danger',
        text: err instanceof Error ? err.message : 'Unable to pause the connection.',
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
        mode: prev?.mode,
        official_url: prev?.official_url,
        state: res.state,
        relay_url: prev?.relay_url,
        route_id: prev?.route_id,
        active_clients: prev?.active_clients ?? 0,
        last_connected_at: prev?.last_connected_at,
        last_error: '',
      }));
      await refreshStatus();
    } catch (err) {
      onNotice?.({
        kind: 'danger',
        text: err instanceof Error ? err.message : 'Unable to resume the connection.',
      });
    } finally {
      if (mountedRef.current) {
        setBusyControl(null);
      }
    }
  };

  const executeTurnOffConnection = async () => {
    setBusyControl('turn_off');
    try {
      const ok = await onApplyPatch(
        {
          channels: {
            app: {
              phone_address: '',
              relay: {
                enabled: false,
              },
            },
          },
        },
        'Turn off phone connection outside home',
      );
      if (ok && mountedRef.current) {
        setPendingOffWarning(null);
        await refreshStatus();
        await refreshDevices();
      }
    } finally {
      if (mountedRef.current) {
        setBusyControl(null);
      }
    }
  };

  const handleRequestTurnOff = () => {
    const affectedPhones = activePhones.filter((p) => {
      const via = (p.via || '').trim().toLowerCase();
      if (effectiveMode === 'address') {
        return via === 'address' || (Boolean(relayStatus?.enabled) && via === 'relay');
      }
      return via === 'relay' || via === 'address';
    });
    if (affectedPhones.length > 0) {
      setPendingOffWarning({ action: 'turn_off', affectedPhones });
      return;
    }
    void executeTurnOffConnection();
  };

  const handleRequestChangeConnection = () => {
    resetWizardState();
    setWizardReturnTarget('overview');
    if (effectiveMode === 'official' || effectiveMode === 'custom') {
      const relayPhones = activePhones.filter((p) => (p.via || '').trim().toLowerCase() === 'relay');
      if (relayPhones.length > 0) {
        setPendingOffWarning({ action: 'switch_to_address', affectedPhones: relayPhones });
        return;
      }
    }
    if (effectiveMode === 'address') {
      const addressPhones = activePhones.filter((p) => (p.via || '').trim().toLowerCase() === 'address');
      if (addressPhones.length > 0) {
        setPendingOffWarning({ action: 'switch_to_official', affectedPhones: addressPhones });
        return;
      }
    }
    setStep('step1_start');
  };

  const handleConfirmPendingWarning = () => {
    if (!pendingOffWarning) return;
    if (pendingOffWarning.action === 'turn_off') {
      void executeTurnOffConnection();
      return;
    }
    setPendingOffWarning(null);
    setStep('step1_start');
  };

  const handleRenameDevice = async (dev: PairedAppDeviceItem) => {
    const nextName = renameDraft.trim();
    if (!nextName) return;
    setBusyDeviceKey(`rename:${dev.id}`);
    try {
      await client.executeOperation('devices.rename', { input: { id: dev.id, name: nextName } });
      if (!mountedRef.current) return;
      setDevices((prev) => prev.map((d) => (d.id === dev.id ? { ...d, name: nextName } : d)));
      setRenamingId(null);
      setRenameDraft('');
      onNotice?.({ kind: 'success', text: `Renamed to ${nextName}.` });
    } catch (err) {
      onNotice?.({
        kind: 'danger',
        text: err instanceof Error ? err.message : 'Unable to rename this device.',
      });
    } finally {
      if (mountedRef.current) {
        setBusyDeviceKey(null);
      }
    }
  };

  const handleTurnOffDeviceNotifications = async (dev: PairedAppDeviceItem) => {
    setBusyDeviceKey(`push_off:${dev.id}`);
    try {
      await client.clearDevicePush(dev.id);
      if (!mountedRef.current) return;
      clearPushTestTimer(dev.id);
      setDevicePushTests((prev) => {
        if (!(dev.id in prev)) return prev;
        const next = { ...prev };
        delete next[dev.id];
        return next;
      });
      setDevices((prev) =>
        prev.map((d) => (d.id === dev.id ? { ...d, push: { state: 'off' } } : d)),
      );
      onNotice?.({ kind: 'success', text: `Notifications turned off for ${dev.name || 'this phone'}.` });
    } catch (err) {
      onNotice?.({
        kind: 'danger',
        text: err instanceof Error ? err.message : 'Unable to turn off notifications for this phone.',
      });
    } finally {
      if (mountedRef.current) {
        setBusyDeviceKey(null);
      }
    }
  };

  const handleToggleGatewayAllowed = async (nextAllowed: boolean) => {
    setSavingGatewayAllowed(true);
    try {
      const ok = await onApplyPatch(
        {
          channels: {
            app: {
              push: {
                gateway_allowed: nextAllowed,
              },
            },
          },
        },
        nextAllowed
          ? "Allow Aura's service for phone notifications"
          : "Turn off Aura's service for phone notifications",
      );
      if (ok && mountedRef.current) {
        await onRefreshConfig?.();
      }
    } finally {
      if (mountedRef.current) {
        setSavingGatewayAllowed(false);
      }
    }
  };

  const handleDisconnectDevice = async (dev: PairedAppDeviceItem) => {
    setBusyDeviceKey(`revoke:${dev.id}`);
    try {
      await client.executeOperation('devices.revoke', { input: { id: dev.id } });
      if (!mountedRef.current) return;
      setDevices((prev) => prev.filter((d) => d.id !== dev.id));
      onNotice?.({ kind: 'success', text: `${dev.name || 'Device'} was disconnected.` });
    } catch (err) {
      onNotice?.({
        kind: 'danger',
        text: err instanceof Error ? err.message : 'Unable to disconnect this device.',
      });
    } finally {
      if (mountedRef.current) {
        setBusyDeviceKey(null);
      }
    }
  };

  const handleCopyPairLink = async (link: string) => {
    clearCopyTimer();
    try {
      if (!navigator.clipboard?.writeText) {
        throw new Error('Clipboard unavailable');
      }
      await navigator.clipboard.writeText(link);
      if (!mountedRef.current) return;
      setCopiedLink(true);
      setShowCopyFallback(false);
      copyTimerRef.current = setTimeout(() => {
        copyTimerRef.current = null;
        if (mountedRef.current) {
          setCopiedLink(false);
        }
      }, 2000);
    } catch {
      if (mountedRef.current) {
        setCopiedLink(false);
        setShowCopyFallback(true);
      }
    }
  };

  const pairLinkValue = pairResult ? pairResult.link || pairResult.uri : '';
  const qrEncoded = useMemo(() => {
    if (!pairLinkValue) return null;
    try {
      return encodeQrMatrix(pairLinkValue);
    } catch {
      return null;
    }
  }, [pairLinkValue]);

  const connectionSummary = useMemo(
    () =>
      buildConnectionSummary({
        mode: effectiveMode,
        relayState: effectiveRelayState,
        relayStatus,
      }),
    [effectiveMode, effectiveRelayState, relayStatus],
  );

  const renderDeviceRow = (dev: PairedAppDeviceItem) => {
    const isPhone = isPhoneDevice(dev);
    const isRenaming = renamingId === dev.id;
    const isBusy =
      busyDeviceKey === `rename:${dev.id}` ||
      busyDeviceKey === `revoke:${dev.id}` ||
      busyDeviceKey === `push_off:${dev.id}`;
    const liveTest = devicePushTests[dev.id];
    const pushState = (dev.push?.state || 'off').trim().toLowerCase();
    const persistedCheck = (dev.push?.check_result || '').trim().toLowerCase();
    const pushHint = devicePushHints[dev.id];

    let pushStatusLabel = 'Off. Questions wait in Inbox.';
    let pushStatusTone: 'ok' | 'warn' | 'muted' = 'muted';
    if (liveTest?.phase === 'sending') {
      pushStatusLabel = 'Sending a test';
      pushStatusTone = 'muted';
    } else if (liveTest?.phase === 'arrived') {
      pushStatusLabel = 'Test notification arrived';
      pushStatusTone = 'ok';
    } else if (liveTest?.phase === 'not_arrived') {
      pushStatusLabel = "The test hasn't arrived yet";
      pushStatusTone = 'warn';
    } else if (pushState === 'unreachable') {
      pushStatusLabel = "Notifications don't reach this phone";
      pushStatusTone = 'warn';
    } else if (pushState === 'on') {
      if (persistedCheck === 'arrived') {
        pushStatusLabel = 'Test notification arrived';
        pushStatusTone = 'ok';
      } else if (persistedCheck === 'not_shown') {
        pushStatusLabel = "The test hasn't arrived yet";
        pushStatusTone = 'warn';
      } else {
        pushStatusLabel = 'Notifications on';
        pushStatusTone = 'ok';
      }
    }

    return (
      <div key={dev.id} data-testid={`device-row-${dev.id}`}>
        <ListRow
          icon={isPhone ? <SmartphoneIcon size={18} /> : <MonitorSmartphoneIcon size={18} />}
          title={dev.name || (isPhone ? 'Phone' : 'Device')}
          meta={formatDeviceSubtitle(dev)}
          action={
            <div className="phones-row-actions">
              <Button
                variant="ghost"
                size="sm"
                disabled={isBusy}
                ariaLabel={`Rename ${dev.name || dev.id}`}
                testId={`rename-device-btn-${dev.id}`}
                onClick={() => {
                  setRenamingId(isRenaming ? null : dev.id);
                  setRenameDraft(dev.name || '');
                }}
              >
                Rename
              </Button>
              <Button
                variant="line"
                size="sm"
                busy={busyDeviceKey === `revoke:${dev.id}`}
                busyLabel="Disconnecting"
                disabled={isBusy}
                ariaLabel={`Disconnect ${dev.name || dev.id}`}
                testId={`disconnect-device-btn-${dev.id}`}
                onClick={() => void handleDisconnectDevice(dev)}
              >
                Disconnect
              </Button>
            </div>
          }
        />
        {isPhone && (
          <div className="phones-push-row" data-testid={`device-push-row-${dev.id}`}>
            <span
              className={`phones-push-status ${
                pushStatusTone === 'ok'
                  ? 'phones-push-status-ok'
                  : pushStatusTone === 'warn'
                    ? 'phones-push-status-warn'
                    : ''
              }`}
              data-testid={`device-push-status-${dev.id}`}
            >
              {pushStatusTone === 'ok' ? (
                <CheckCircleIcon size={14} />
              ) : pushStatusTone === 'warn' ? (
                <AlertTriangleIcon size={14} />
              ) : (
                <ClockBellIcon size={14} />
              )}
              <span>{pushStatusLabel}</span>
            </span>
            <div className="phones-row-actions">
              {(pushState === 'on' || pushState === 'unreachable') && (
                <Button
                  variant="line"
                  size="sm"
                  busy={liveTest?.phase === 'sending'}
                  busyLabel="Sending a test"
                  disabled={isBusy}
                  testId={`send-push-test-btn-${dev.id}`}
                  onClick={() => void triggerPushTestForDevice(dev.id, dev.name || 'Phone')}
                >
                  {liveTest?.phase === 'not_arrived' ? 'Send another test' : 'Send a test'}
                </Button>
              )}
              {pushState === 'on' && (
                <Button
                  variant="ghost"
                  size="sm"
                  busy={busyDeviceKey === `push_off:${dev.id}`}
                  busyLabel="Turning off"
                  disabled={isBusy}
                  testId={`turn-off-push-btn-${dev.id}`}
                  onClick={() => void handleTurnOffDeviceNotifications(dev)}
                >
                  Turn off
                </Button>
              )}
              {pushState === 'off' && (
                <Button
                  variant="line"
                  size="sm"
                  disabled={isBusy}
                  testId={`turn-on-push-btn-${dev.id}`}
                  onClick={() =>
                    setDevicePushHints((prev) => ({
                      ...prev,
                      [dev.id]: `Open Aura on ${dev.name || 'this phone'} and open Settings, Notifications to turn them on.`,
                    }))
                  }
                >
                  Turn on
                </Button>
              )}
            </div>
          </div>
        )}
        {isPhone && pushHint && (
          <p className="phones-push-hint" data-testid={`device-push-hint-${dev.id}`}>
            {pushHint}
          </p>
        )}
        {isRenaming && (
          <div className="phones-inline-form" data-testid={`rename-form-${dev.id}`}>
            <input
              className="phones-input"
              aria-label={`New name for ${dev.name || dev.id}`}
              value={renameDraft}
              onChange={(e) => setRenameDraft(e.target.value)}
              placeholder="Enter a name"
            />
            <Button
              variant="solid"
              size="sm"
              busy={busyDeviceKey === `rename:${dev.id}`}
              disabled={!renameDraft.trim()}
              testId={`save-rename-btn-${dev.id}`}
              onClick={() => void handleRenameDevice(dev)}
            >
              Save
            </Button>
            <Button
              variant="ghost"
              size="sm"
              onClick={() => {
                setRenamingId(null);
                setRenameDraft('');
              }}
            >
              Cancel
            </Button>
          </div>
        )}
      </div>
    );
  };

  if (step === 'device_limit') {
    return (
      <div className="phones-wizard" data-testid="phones-device-limit-view">
        <AttentionCard
          kind="permission"
          badgeLabel="Limit reached"
          title="You have 16 devices"
          body="That is the most Aura allows. Disconnect one you no longer use."
          primaryAction={{
            label: 'Show my devices',
            testId: 'device-limit-show-btn',
            onClick: () => {
              resetWizardState();
              setStep('overview');
            },
          }}
        />
      </div>
    );
  }

  if (step === 'step1_start') {
    return (
      <div className="phones-wizard" data-testid="pair-step-1-start">
        <div className="phones-heading-group">
          <h2 className="phones-title">Connect your phone</h2>
          <p className="phones-subtitle">Chat, answer questions, and get results from anywhere.</p>
        </div>

        <div className="phones-list">
          <ListRow
            icon={<GlobeIcon size={18} />}
            title="Works outside your home too"
            meta="Aura uses an encrypted relay, there is nothing to set up on your router"
          />
          <ListRow
            icon={<ShieldLockIcon size={18} />}
            title="Nobody in between can read it"
            meta="Only your phone and your computer have the keys"
          />
          <ListRow
            icon={<XIcon size={18} />}
            title="You can turn it off anytime"
            meta="In Settings, Phones and computers"
          />
        </div>

        {configLockedFile !== null && (
          <AttentionCard
            kind="permission"
            badgeLabel="Read-only setting"
            title="Your settings are managed by a file"
            body={
              configLockedFile
                ? `Aura cannot change this while settings are locked by ${configLockedFile}.`
                : 'Aura cannot change this while settings are managed by a configuration file.'
            }
            primaryAction={{
              label: showYamlHelp ? 'Hide instructions' : 'Show me how',
              testId: 'config-locked-show-how-btn',
              onClick: () => setShowYamlHelp((prev) => !prev),
            }}
            secondaryActions={[
              {
                label: 'Back',
                variant: 'ghost',
                onClick: () => {
                  resetWizardState();
                  setStep('overview');
                },
              },
            ]}
          />
        )}

        {configLockedFile !== null && showYamlHelp && (
          <div className="phones-fallback-box" data-testid="config-locked-instructions">
            <p className="phones-note-meta">Add this to your configuration file and reload Aura:</p>
            <pre className="phones-code-block">
              {buildFileConfigExample({
                mode: lastAttemptedMode,
                officialUrl,
                customUrl: customRelayInput,
                phoneAddress: ownAddressInput,
              })}
            </pre>
          </div>
        )}

        {turnOnFailure === 'unreachable' && (
          <AttentionCard
            kind="question"
            badgeLabel="Couldn't connect"
            title="Couldn't turn this on"
            body="Aura can't reach the connection service. Check this computer's internet. Nothing was changed."
            primaryAction={{
              label: 'Try again',
              busy: turningOn,
              busyLabel: 'Turning on',
              testId: 'relay-unreachable-retry-btn',
              onClick: () => void runEnableConnection({ mode: 'official' }),
            }}
            secondaryActions={[
              {
                label: 'Use my own address',
                variant: 'line',
                testId: 'relay-unreachable-own-addr-btn',
                onClick: () => {
                  setTurnOnFailure(null);
                  setStep('step1_address');
                },
              },
            ]}
          />
        )}

        <div className="phones-actions">
          {officialUrl ? (
            <Button
              variant="solid"
              size="md"
              busy={turningOn}
              busyLabel="Turning on"
              testId="pair-turn-on-official-btn"
              onClick={() => void runEnableConnection({ mode: 'official' })}
            >
              Turn on and show the code
            </Button>
          ) : (
            <Button
              variant="solid"
              size="md"
              testId="pair-use-own-address-primary-btn"
              onClick={() => setStep('step1_address')}
            >
              Use my own address
            </Button>
          )}
          {turningOn ? (
            <Button
              variant="line"
              size="md"
              testId="pair-turn-on-cancel-btn"
              onClick={handleCancelTurnOn}
            >
              Cancel
            </Button>
          ) : (
            <>
              {officialUrl && (
                <Button
                  variant="ghost"
                  size="md"
                  testId="pair-use-own-address-btn"
                  onClick={() => {
                    setTurnOnFailure(null);
                    setStep('step1_address');
                  }}
                >
                  Use my own address
                </Button>
              )}
              <Button
                variant="ghost"
                size="md"
                testId="pair-use-custom-relay-btn"
                onClick={() => {
                  setTurnOnFailure(null);
                  setStep('step1_custom_relay');
                }}
              >
                Use another relay
              </Button>
              <Button
                variant="ghost"
                size="md"
                testId="pair-start-back-btn"
                onClick={() => {
                  resetWizardState();
                  setStep('overview');
                }}
              >
                Back
              </Button>
            </>
          )}
        </div>
      </div>
    );
  }

  if (step === 'step1_address') {
    return (
      <div className="phones-wizard" data-testid="pair-step-1-address">
        <div className="phones-heading-group">
          <h2 className="phones-title">Use your own address</h2>
          <p className="phones-subtitle">
            Enter the web address your phone will use to reach this Aura directly.
          </p>
        </div>

        <div className="phones-field-stack">
          <div className="phones-field">
            <label className="phones-field-label" htmlFor="phones-own-address-input">
              Your Aura address
            </label>
            <input
              id="phones-own-address-input"
              type="url"
              className="phones-input phones-input-mono"
              placeholder="https://aura.example.com"
              value={ownAddressInput}
              onChange={(e) => {
                setOwnAddressInput(e.target.value);
                setOwnAddressError(null);
                setAddressProblem(null);
              }}
              data-testid="own-address-input"
            />
            {ownAddressError && (
              <p className="phones-inline-error" role="alert" data-testid="own-address-validation-error">
                {ownAddressError}
              </p>
            )}
          </div>
        </div>

        {configLockedFile !== null && (
          <AttentionCard
            kind="permission"
            badgeLabel="Read-only setting"
            title="Your settings are managed by a file"
            body={
              configLockedFile
                ? `Aura cannot change this while settings are locked by ${configLockedFile}.`
                : 'Aura cannot change this while settings are managed by a configuration file.'
            }
            primaryAction={{
              label: showYamlHelp ? 'Hide instructions' : 'Show me how',
              testId: 'config-locked-show-how-btn',
              onClick: () => setShowYamlHelp((prev) => !prev),
            }}
          />
        )}

        {configLockedFile !== null && showYamlHelp && (
          <div className="phones-fallback-box" data-testid="config-locked-instructions">
            <p className="phones-note-meta">Add this to your configuration file and reload Aura:</p>
            <pre className="phones-code-block">
              {buildFileConfigExample({
                mode: 'address',
                phoneAddress: ownAddressInput,
              })}
            </pre>
          </div>
        )}

        {addressProblem?.kind === 'no_answer' && (
          <AttentionCard
            kind="question"
            badgeLabel="Address check"
            title="No answer at this address"
            body={`Aura asked ${addressProblem.host} and got no answer. Some home routers block this test, so your phone may still reach it.`}
            primaryAction={{
              label: 'Change the address',
              testId: 'address-change-btn',
              onClick: () => setAddressProblem(null),
            }}
            secondaryActions={[
              {
                label: 'Use it anyway',
                variant: 'line',
                busy: turningOn,
                busyLabel: 'Turning on',
                testId: 'address-use-anyway-btn',
                onClick: () =>
                  void runEnableConnection({ mode: 'address', address: ownAddressInput.trim() }),
              },
            ]}
          />
        )}

        {addressProblem?.kind === 'private' && (
          <AttentionCard
            kind="question"
            badgeLabel="Home or private address"
            title="This address only works at home"
            body={`Aura does not dial private or VPN addresses like ${addressProblem.host}. Your phone will test it when you scan.`}
            primaryAction={{
              label: 'Change the address',
              testId: 'address-change-btn',
              onClick: () => setAddressProblem(null),
            }}
            secondaryActions={[
              {
                label: 'Use it anyway',
                variant: 'line',
                busy: turningOn,
                busyLabel: 'Turning on',
                testId: 'address-use-anyway-btn',
                onClick: () =>
                  void runEnableConnection({ mode: 'address', address: ownAddressInput.trim() }),
              },
            ]}
          />
        )}

        {addressProblem?.kind === 'other_server' && (
          <AttentionCard
            kind="permission"
            badgeLabel="Wrong server"
            title="A different Aura answers there"
            body={`Another Aura server answered at ${addressProblem.host}. Check the address and try a different one.`}
            primaryAction={{
              label: 'Change the address',
              testId: 'address-change-btn',
              onClick: () => setAddressProblem(null),
            }}
          />
        )}

        <div className="phones-actions">
          <Button
            variant="solid"
            size="md"
            busy={checkingAddress || turningOn}
            busyLabel={checkingAddress ? 'Checking' : 'Turning on'}
            testId="own-address-submit-btn"
            onClick={() => void handleCheckAndUseOwnAddress()}
          >
            Check and turn on
          </Button>
          {turningOn ? (
            <Button variant="line" size="md" onClick={handleCancelTurnOn}>
              Cancel
            </Button>
          ) : (
            <Button
              variant="ghost"
              size="md"
              testId="own-address-back-btn"
              onClick={() => {
                setAddressProblem(null);
                setOwnAddressError(null);
                setStep('step1_start');
              }}
            >
              Back
            </Button>
          )}
        </div>
      </div>
    );
  }

  if (step === 'step1_custom_relay') {
    return (
      <div className="phones-wizard" data-testid="pair-step-1-custom-relay">
        <div className="phones-heading-group">
          <h2 className="phones-title">Use another relay</h2>
          <p className="phones-subtitle">Enter the address of your own Aura relay server.</p>
        </div>

        <div className="phones-field-stack">
          <div className="phones-field">
            <label className="phones-field-label" htmlFor="phones-custom-relay-input">
              Relay address
            </label>
            <input
              id="phones-custom-relay-input"
              type="url"
              className="phones-input phones-input-mono"
              placeholder="wss://relay.example.com"
              value={customRelayInput}
              onChange={(e) => {
                setCustomRelayInput(e.target.value);
                setCustomRelayError(null);
                setTurnOnFailure(null);
              }}
              data-testid="custom-relay-input"
            />
            {customRelayError && (
              <p className="phones-inline-error" role="alert" data-testid="custom-relay-validation-error">
                {customRelayError}
              </p>
            )}
          </div>
        </div>

        {configLockedFile !== null && (
          <AttentionCard
            kind="permission"
            badgeLabel="Read-only setting"
            title="Your settings are managed by a file"
            body={
              configLockedFile
                ? `Aura cannot change this while settings are locked by ${configLockedFile}.`
                : 'Aura cannot change this while settings are managed by a configuration file.'
            }
            primaryAction={{
              label: showYamlHelp ? 'Hide instructions' : 'Show me how',
              testId: 'config-locked-show-how-btn',
              onClick: () => setShowYamlHelp((prev) => !prev),
            }}
          />
        )}

        {configLockedFile !== null && showYamlHelp && (
          <div className="phones-fallback-box" data-testid="config-locked-instructions">
            <p className="phones-note-meta">Add this to your configuration file and reload Aura:</p>
            <pre className="phones-code-block">
              {buildFileConfigExample({
                mode: 'custom',
                customUrl: customRelayInput,
              })}
            </pre>
          </div>
        )}

        {turnOnFailure === 'unreachable' && (
          <AttentionCard
            kind="question"
            badgeLabel="Couldn't connect"
            title="Couldn't turn this on"
            body="Aura can't reach that relay. Check the address and try again. Nothing was changed."
            primaryAction={{
              label: 'Try again',
              busy: turningOn,
              busyLabel: 'Turning on',
              testId: 'custom-relay-retry-btn',
              onClick: () => void runEnableConnection({ mode: 'custom', url: customRelayInput.trim() }),
            }}
            secondaryActions={[
              {
                label: 'Use my own address',
                variant: 'line',
                onClick: () => {
                  setTurnOnFailure(null);
                  setStep('step1_address');
                },
              },
            ]}
          />
        )}

        <div className="phones-actions">
          <Button
            variant="solid"
            size="md"
            busy={turningOn}
            busyLabel="Turning on"
            testId="custom-relay-submit-btn"
            onClick={() => void handleSubmitCustomRelay()}
          >
            Turn on and show the code
          </Button>
          {turningOn ? (
            <Button variant="line" size="md" onClick={handleCancelTurnOn}>
              Cancel
            </Button>
          ) : (
            <Button
              variant="ghost"
              size="md"
              onClick={() => {
                setCustomRelayError(null);
                setTurnOnFailure(null);
                setStep('step1_start');
              }}
            >
              Back
            </Button>
          )}
        </div>
      </div>
    );
  }

  if (step === 'step2_scan') {
    return (
      <div className="phones-wizard" data-testid="pair-step-2-scan">
        <div className="phones-heading-group">
          <h2 className="phones-title">Scan this with your phone</h2>
          <p className="phones-subtitle">
            Use the phone&apos;s normal camera. The code works once and changes every 5 minutes.
          </p>
        </div>

        {relayStatus?.enabled && effectiveRelayState === 'paused' && (
          <AttentionCard
            kind="permission"
            badgeLabel="Paused"
            title="Paused. Your phones can't reach Aura."
            body="Resume the connection so your phone can connect after scanning."
            primaryAction={{
              label: 'Resume',
              busy: busyControl === 'resume',
              busyLabel: 'Resuming',
              testId: 'pair-step2-resume-btn',
              onClick: () => void handleResumeRelay(),
            }}
            testId="pair-step2-paused-banner"
          />
        )}

        {pairError ? (
          <LoadError
            variant="failed"
            title="Couldn't create a code"
            description={pairError}
            retryBusy={issuingPair}
            onRetry={() => void issuePhonePairCode()}
          />
        ) : !pairResult ? (
          <Skeleton rows={3} label="Creating a pairing code" testId="pair-code-loading" />
        ) : (
          <>
            <div className="phones-qr-row">
              <div className="phones-qr-frame">
                {qrEncoded ? (
                  <svg
                    role="img"
                    aria-label="Phone pairing QR code"
                    viewBox={`0 0 ${qrEncoded.size + QR_QUIET_ZONE * 2} ${qrEncoded.size + QR_QUIET_ZONE * 2}`}
                    width={220}
                    height={220}
                    shapeRendering="crispEdges"
                    data-testid="phones-pair-qr-svg"
                    data-qr-version={qrEncoded.version}
                    data-qr-size={qrEncoded.size}
                    data-pair-link={pairLinkValue}
                    data-code-id={pairResult.code_id || ''}
                  >
                    <rect
                      width={qrEncoded.size + QR_QUIET_ZONE * 2}
                      height={qrEncoded.size + QR_QUIET_ZONE * 2}
                      fill="var(--qr-bg)"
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
                            fill="var(--qr-fg)"
                          />
                        ) : null,
                      ),
                    )}
                  </svg>
                ) : (
                  <p className="phones-note-meta" data-testid="phones-pair-qr-fallback">
                    QR display unavailable. Use Copy a link instead.
                  </p>
                )}
              </div>

              <div className="phones-qr-steps">
                <div className="phones-qr-step">
                  <span className="phones-step-badge" aria-hidden="true">
                    1
                  </span>
                  <span className="phones-step-text">Point your phone&apos;s camera here</span>
                </div>
                <div className="phones-qr-step">
                  <span className="phones-step-badge" aria-hidden="true">
                    2
                  </span>
                  <span className="phones-step-text">
                    No Aura app yet? The code opens the download. Then scan again
                  </span>
                </div>
                <div className="phones-qr-step">
                  <span className="phones-step-badge" aria-hidden="true">
                    3
                  </span>
                  <span className="phones-step-text">Check that both screens show the same number</span>
                </div>
                <p className="phones-note-meta">For Android phones. iPhone comes later.</p>
              </div>
            </div>

            <div className="phones-wait-bar" role="status" aria-live="polite">
              <span className="phones-wait-dot" aria-hidden="true" />
              <span className="phones-wait-label">Waiting for your phone</span>
              <Button
                variant="line"
                size="md"
                icon={copiedLink ? <CheckCircleIcon size={15} /> : <CopyIcon size={15} />}
                testId="copy-phone-link-btn"
                onClick={() => void handleCopyPairLink(pairLinkValue)}
              >
                {copiedLink ? 'Link copied' : 'Copy a link instead'}
              </Button>
            </div>

            {showCopyFallback && (
              <div className="phones-field" data-testid="copy-link-fallback">
                <label className="phones-field-label" htmlFor="phones-copy-link-input">
                  Copy this link and open it on your phone
                </label>
                <input
                  id="phones-copy-link-input"
                  readOnly
                  className="phones-input phones-input-mono"
                  value={pairLinkValue}
                  onFocus={(e) => e.currentTarget.select()}
                />
              </div>
            )}
          </>
        )}

        <div className="phones-actions">
          <Button
            variant="ghost"
            size="sm"
            testId="pair-step2-cancel-btn"
            onClick={() => {
              resetWizardState();
              setStep('overview');
            }}
          >
            Cancel
          </Button>
        </div>
      </div>
    );
  }

  if (step === 'step3_approve' && activeApproval) {
    const p = activeApproval.pairing;
    const deviceLabel = p?.device_name || 'Your phone';
    const matchNumber = p?.match_number || '';
    const abilities = p?.abilities || [];
    const isPhone = !p || (p.platform !== 'linux' && p.platform !== 'macos' && p.platform !== 'windows');

    return (
      <div className="phones-wizard" data-testid="pair-step-3-approve">
        <div className="phones-heading-group">
          <h2 className="phones-title">{isPhone ? 'Is this your phone?' : 'Connect this device?'}</h2>
          <p className="phones-subtitle">{deviceLabel} scanned the code just now.</p>
        </div>

        {matchNumber && (
          <div className="phones-match-box" data-testid="pair-approve-match-box">
            <strong className="phones-match-number" data-testid="pair-approve-match-number">
              {matchNumber}
            </strong>
            <p className="phones-match-hint">
              Your phone must show the same number. If it shows another one, or none, block it.
            </p>
          </div>
        )}

        {abilities.length > 0 && (
          <section className="phones-section">
            <h3 className="phones-section-title">It will be able to</h3>
            <div className="phones-list">
              {abilities.map((ability) => (
                <ListRow
                  key={ability}
                  icon={
                    <span className="phones-check-icon" aria-hidden="true">
                      <CheckCircleIcon size={18} />
                    </span>
                  }
                  title={ability}
                />
              ))}
            </div>
          </section>
        )}

        {approvalError && (
          <p className="phones-inline-error" role="alert" data-testid="pair-approve-error">
            {approvalError}
          </p>
        )}

        <div className="phones-actions">
          <Button
            variant="solid"
            size="md"
            busy={resolvingApproval}
            busyLabel="Connecting"
            testId="pair-approve-yes-btn"
            onClick={() => void resolvePairingApproval(activeApproval, 'approve')}
          >
            Yes, connect it
          </Button>
          <Button
            variant="danger"
            size="md"
            disabled={resolvingApproval}
            testId="pair-approve-no-btn"
            onClick={() => void resolvePairingApproval(activeApproval, 'reject')}
          >
            No, block it
          </Button>
        </div>
      </div>
    );
  }

  if (step === 'step4_done' && connectedDevice) {
    const worksOutside = connectedDevice.via === 'relay' || connectedDevice.via === 'address';
    return (
      <div className="phones-wizard" data-testid="pair-step-4-done">
        <div className="phones-heading-group">
          <h2 className="phones-title">{connectedDevice.name} is connected</h2>
          <p className="phones-subtitle">You can put your phone away. Aura will find you there.</p>
        </div>

        <div className="phones-done-checks" data-testid="pair-done-checks">
          {worksOutside && (
            <div className="phones-done-item" data-testid="pair-done-outside-check">
              <span className="phones-check-icon" aria-hidden="true">
                <CheckCircleIcon size={20} />
              </span>
              <div className="phones-done-item-copy">
                <span className="phones-done-item-title">Works outside your home</span>
                <span className="phones-done-item-meta">
                  {connectedDevice.via === 'relay'
                    ? 'Tested through the encrypted relay'
                    : 'Using your own address'}
                </span>
              </div>
            </div>
          )}

          {wizardPushPhase === 'waiting_phone' && (
            <div className="phones-done-item" data-testid="pair-done-waiting-phone">
              <span className="phones-info-icon" aria-hidden="true">
                <ClockBellIcon size={20} />
              </span>
              <div className="phones-done-item-copy">
                <span className="phones-done-item-title">
                  {connectedDevice.name} is asking you about notifications
                </span>
                <span className="phones-done-item-meta">
                  Allow them on your phone so Aura can run a quick test.
                </span>
              </div>
            </div>
          )}

          {wizardPushPhase === 'sending' && (
            <div className="phones-done-item" data-testid="pair-done-sending-test">
              <span className="phones-info-icon" aria-hidden="true">
                <ClockBellIcon size={20} />
              </span>
              <div className="phones-done-item-copy">
                <span className="phones-done-item-title">Sending a test</span>
                <span className="phones-done-item-meta">
                  Checking that notifications reach {connectedDevice.name}.
                </span>
              </div>
            </div>
          )}

          {wizardPushPhase === 'arrived' && (
            <div className="phones-done-item" data-testid="pair-done-test-arrived">
              <span className="phones-check-icon" aria-hidden="true">
                <CheckCircleIcon size={20} />
              </span>
              <div className="phones-done-item-copy">
                <span className="phones-done-item-title">Test notification arrived</span>
                <span className="phones-done-item-meta">{formatAfterMsCopy(wizardPushAfterMs)}</span>
              </div>
            </div>
          )}

          {wizardPushPhase === 'off' && (
            <div className="phones-done-item" data-testid="pair-done-notifications-off">
              <span className="phones-warn-icon" aria-hidden="true">
                <ClockBellIcon size={20} />
              </span>
              <div className="phones-done-item-copy">
                <span className="phones-done-item-title">Off. Questions wait in Inbox.</span>
                <span className="phones-done-item-meta">
                  You can turn notifications on later in Aura on {connectedDevice.name}.
                </span>
              </div>
            </div>
          )}
        </div>

        {wizardPushPhase === 'not_arrived' && (
          <AttentionCard
            kind="question"
            badgeLabel="Notifications"
            title="The test hasn't arrived yet"
            body={`${connectedDevice.name} is connected and works. Only notifications are missing. Is it online, and are notifications allowed?`}
            primaryAction={{
              label: 'Send another test',
              testId: 'pair-done-retry-test-btn',
              onClick: () => {
                if (connectedDevice.id) {
                  void triggerPushTestForDevice(connectedDevice.id, connectedDevice.name, { isWizard: true });
                }
              },
            }}
            secondaryActions={[
              {
                label: 'Skip',
                variant: 'line',
                testId: 'pair-done-skip-btn',
                onClick: () => {
                  resetWizardState();
                  setStep('overview');
                  void refreshDevices();
                },
              },
            ]}
            testId="pair-done-test-not-arrived"
          />
        )}

        {wizardPushPhase !== 'not_arrived' && (
          <div className="phones-actions">
            {wizardPushPhase === 'waiting_phone' || wizardPushPhase === 'sending' ? (
              <Button
                variant="line"
                size="md"
                testId="pair-done-skip-btn"
                onClick={() => {
                  resetWizardState();
                  setStep('overview');
                  void refreshDevices();
                }}
              >
                Skip
              </Button>
            ) : (
              <Button
                variant="solid"
                size="md"
                testId="pair-done-btn"
                onClick={() => {
                  resetWizardState();
                  setStep('overview');
                  void refreshDevices();
                }}
              >
                Done
              </Button>
            )}
          </div>
        )}

        {activeDevices.length > 0 && (
          <section className="phones-section">
            <h3 className="phones-section-title">Your devices</h3>
            <div className="phones-list">{activeDevices.map(renderDeviceRow)}</div>
          </section>
        )}
      </div>
    );
  }

  return (
    <div className="phones-page" data-testid="phones-and-computers-panel">
      <section className="phones-section" aria-label="Phones">
        <h2 className="phones-section-title">Phones</h2>
        {loadingDevices && devices.length === 0 ? (
          <Skeleton rows={2} label="Loading connected phones" />
        ) : devicesError ? (
          <LoadError
            variant="failed"
            title="Couldn't load your phones"
            description={devicesError}
            retryBusy={loadingDevices}
            onRetry={() => void refreshDevices()}
          />
        ) : activePhones.length === 0 ? (
          <EmptyState
            icon={<SmartphoneIcon size={20} />}
            title="No phones connected yet"
            description="Chat, answer questions, and get results from anywhere."
            action={{
              label: 'Connect your phone',
              onClick: () => void handleStartConnectPhone(),
            }}
            testId="phones-empty-state"
          />
        ) : (
          <div className="phones-list">
            {activePhones.map(renderDeviceRow)}
            <div className="phones-actions">
              <Button
                variant="solid"
                size="md"
                testId="connect-phone-btn"
                onClick={() => void handleStartConnectPhone()}
              >
                Connect a phone
              </Button>
            </div>
          </div>
        )}
      </section>

      {otherDevices.length > 0 && (
        <section className="phones-section" aria-label="Other devices">
          <h2 className="phones-section-title">Other devices</h2>
          <div className="phones-list">{otherDevices.map(renderDeviceRow)}</div>
        </section>
      )}

      <section className="phones-section" aria-label="Notifications" data-testid="phones-notifications-section">
        <h2 className="phones-section-title">Notifications</h2>
        <label className="phones-toggle-row" htmlFor="phones-gateway-allowed-toggle">
          <span className="phones-toggle-copy">
            <span className="phones-toggle-title">Use Aura&apos;s service for notifications</span>
            <span className="phones-note-meta">
              Messages pass through Aura&apos;s service and Google. Only your phone can read them.
            </span>
          </span>
          <input
            id="phones-gateway-allowed-toggle"
            type="checkbox"
            className="phones-toggle-input"
            checked={savedConfig.gatewayAllowed}
            disabled={savingGatewayAllowed || savedConfig.configMode === 'gitops_locked'}
            data-testid="gateway-allowed-toggle"
            onChange={(e) => void handleToggleGatewayAllowed(e.target.checked)}
          />
        </label>
        <details className="phones-details" data-testid="notifications-learn-more">
          <summary className="phones-details-summary">Learn more</summary>
          <div className="phones-details-body">
            <p className="phones-note-meta">
              Aura&apos;s service sees the server key, a phone&apos;s Google token, the address of your server, and the
              time, size, and priority of each message.
            </p>
            <p className="phones-note-meta">
              Google sees the token, and the time, size, and priority. Neither sees title, text, event type, or
              reference.
            </p>
          </div>
        </details>
      </section>

      <section className="phones-section" aria-label="From outside your home">
        <h2 className="phones-section-title">From outside your home</h2>

        {statusError && (
          <LoadError
            variant="failed"
            title="Couldn't check connection status"
            description={statusError}
            retryBusy={loadingStatus}
            onRetry={() => void refreshStatus()}
          />
        )}

        {pendingOffWarning && (
          <AttentionCard
            kind="permission"
            badgeLabel="Confirm change"
            title={
              pendingOffWarning.affectedPhones.length === 1
                ? '1 phone will stop working'
                : `${pendingOffWarning.affectedPhones.length} phones will stop working`
            }
            body={`${formatAffectedNames(pendingOffWarning.affectedPhones)} ${
              pendingOffWarning.affectedPhones.length === 1 ? 'reaches' : 'reach'
            } Aura through this connection. To use ${
              pendingOffWarning.affectedPhones.length === 1 ? 'it' : 'them'
            } again you scan a new code.`}
            primaryAction={{
              label: pendingOffWarning.action === 'turn_off' ? 'Turn off' : 'Continue',
              busy: busyControl === 'turn_off',
              busyLabel: 'Turning off',
              testId: 'confirm-turn-off-btn',
              onClick: handleConfirmPendingWarning,
            }}
            secondaryActions={[
              {
                label: 'Keep it on',
                variant: 'line',
                disabled: busyControl === 'turn_off',
                testId: 'keep-connection-on-btn',
                onClick: () => setPendingOffWarning(null),
              },
            ]}
            testId="turn-off-affected-warning"
          />
        )}

        <div className="phones-connection-summary" data-testid="connection-summary-row">
          <div className="phones-connection-copy">
            <div className="phones-connection-line" data-testid="connection-summary-headline">
              {connectionSummary.tone === 'warn' ? (
                <AlertTriangleIcon size={16} />
              ) : connectionSummary.tone === 'ok' ? (
                <CheckCircleIcon size={16} />
              ) : (
                <ClockBellIcon size={16} />
              )}
              <span>Connection: {connectionSummary.headline}</span>
            </div>
            {connectionSummary.detail && (
              <p className="phones-note-meta">{connectionSummary.detail}</p>
            )}
          </div>

          <div className="phones-row-actions">
            {relayStatus?.enabled && effectiveRelayState !== 'paused' && (
              <Button
                variant="line"
                size="sm"
                busy={busyControl === 'pause'}
                busyLabel="Pausing"
                disabled={busyControl !== null}
                testId="connection-pause-btn"
                onClick={() => void handlePauseRelay()}
              >
                Pause
              </Button>
            )}
            {relayStatus?.enabled && effectiveRelayState === 'paused' && (
              <Button
                variant="solid"
                size="sm"
                busy={busyControl === 'resume'}
                busyLabel="Resuming"
                disabled={busyControl !== null}
                testId="connection-resume-btn"
                onClick={() => void handleResumeRelay()}
              >
                Resume
              </Button>
            )}
            {effectiveMode === 'off' ? (
              <Button
                variant="line"
                size="sm"
                testId="connection-turn-on-btn"
                onClick={() => {
                  resetWizardState();
                  setWizardReturnTarget('overview');
                  setStep('step1_start');
                }}
              >
                Turn on
              </Button>
            ) : (
              <>
                <Button
                  variant="ghost"
                  size="sm"
                  disabled={busyControl !== null}
                  testId="connection-change-btn"
                  onClick={handleRequestChangeConnection}
                >
                  Change
                </Button>
                <Button
                  variant="danger"
                  size="sm"
                  busy={busyControl === 'turn_off'}
                  busyLabel="Turning off"
                  disabled={busyControl !== null}
                  testId="connection-turn-off-btn"
                  onClick={handleRequestTurnOff}
                >
                  Turn off
                </Button>
              </>
            )}
          </div>
        </div>

        <details
          className="phones-details"
          data-testid="connection-technical-details"
          onToggle={(e) => setDetailsOpen(e.currentTarget.open)}
        >
          <summary className="phones-details-summary">Technical details</summary>
          <div className="phones-details-body">
            <div className="phones-detail-row">
              <span className="phones-detail-key">Mode</span>
              <span className="phones-detail-val">{effectiveMode}</span>
            </div>
            <div className="phones-detail-row">
              <span className="phones-detail-key">Relay address</span>
              <span className="phones-detail-val">
                {relayStatus?.relay_url || savedConfig.relayUrl || 'None'}
              </span>
            </div>
            <div className="phones-detail-row">
              <span className="phones-detail-key">Own address</span>
              <span className="phones-detail-val">
                {savedConfig.phoneAddress || savedConfig.publicBaseUrl || 'None'}
              </span>
            </div>
            {relayStatus?.last_connected_at && (
              <div className="phones-detail-row">
                <span className="phones-detail-key">Last connected</span>
                <span className="phones-detail-val">
                  {formatSinceTime(relayStatus.last_connected_at) || relayStatus.last_connected_at}
                </span>
              </div>
            )}
            {relayStatus?.last_error && (
              <div className="phones-detail-row">
                <span className="phones-detail-key">Last error</span>
                <span className="phones-detail-val">{relayStatus.last_error}</span>
              </div>
            )}
            {serverFingerprint && (
              <div className="phones-detail-row">
                <span className="phones-detail-key">Server fingerprint</span>
                <span className="phones-detail-val">{serverFingerprint}</span>
              </div>
            )}
          </div>
        </details>
      </section>
    </div>
  );
}
