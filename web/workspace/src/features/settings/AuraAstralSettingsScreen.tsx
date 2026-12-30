import { useCallback, useEffect, useMemo, useState } from 'react';
import type { AuraWorkspaceClient } from '../../api/client';
import type {
  AstralDiscoveredModel,
  AstralGroundingPreset,
  AstralOverlayExclusionResult,
  AstralPermissionKind,
  AstralPermissionStatus,
  AstralProfileResponse,
  AstralRunningApp,
  ConfigDocumentResponse,
  DesktopProfile,
  SecretMeta,
} from '../../api/types';
import {
  AlertTriangleIcon,
  MonitorSmartphoneIcon,
  RefreshIcon,
  ShieldLockIcon,
  SparklesIcon,
} from '../../components/Icons';

interface AuraAstralSettingsScreenProps {
  client: AuraWorkspaceClient;
  doc: ConfigDocumentResponse | null;
  deviceId?: string;
  onApplyPatch: (
    patch: Record<string, unknown>,
    reason: string,
    onCommitted?: () => Promise<void>,
  ) => Promise<boolean>;
  onOpenModels?: () => void;
  onNotice?: (notice: { kind: 'success' | 'danger'; text: string } | null) => void;
}

interface PermissionChecklistItem {
  kind: AstralPermissionKind;
  title: string;
  description: string;
  granted: boolean;
  optionalForGuide?: boolean;
}

interface GroundingPresetOption {
  id: AstralGroundingPreset;
  title: string;
  badge: string;
  description: string;
}

const GROUNDING_PRESETS: GroundingPresetOption[] = [
  {
    id: 'cloud_live',
    title: 'Cloud Live',
    badge: 'Default · No GPU required',
    description: 'Uses your configured cloud AI vision provider over already-masked screenshots.',
  },
  {
    id: 'hybrid_turbo',
    title: 'Hybrid Turbo',
    badge: 'Local GPU + Cloud Fallback',
    description: 'Uses a local or homelab vision server for fast canvas clicks, falling back automatically to Cloud Live if busy or unsure.',
  },
  {
    id: 'local_only',
    title: '100% Local',
    badge: 'Never leaves your network',
    description: 'Locks AI reasoning, voice/vision, and canvas grounding strictly to local or homelab servers with zero cloud traffic.',
  },
];

function readBoolPath(root: Record<string, unknown> | undefined, path: string[]): boolean {
  let cursor: unknown = root;
  for (const segment of path) {
    if (!cursor || typeof cursor !== 'object' || Array.isArray(cursor)) {
      return false;
    }
    cursor = (cursor as Record<string, unknown>)[segment];
  }
  return cursor === true;
}

function readStringPath(root: Record<string, unknown> | undefined, path: string[]): string {
  let cursor: unknown = root;
  for (const segment of path) {
    if (!cursor || typeof cursor !== 'object' || Array.isArray(cursor)) {
      return '';
    }
    cursor = (cursor as Record<string, unknown>)[segment];
  }
  return typeof cursor === 'string' ? cursor : '';
}

function parseGroundingPreset(raw: string): AstralGroundingPreset {
  if (raw === 'hybrid_turbo' || raw === 'local_only') return raw;
  return 'cloud_live';
}

function voiceModeLabel(mode: AstralProfileResponse['voice_mode']): string {
  switch (mode) {
    case 'full_duplex':
      return 'Live Voice Ready';
    case 'cascade':
      return 'Voice Assistant Ready';
    default:
      return 'Text Guidance';
  }
}

function visionModeLabel(mode: AstralProfileResponse['vision_mode']): string {
  switch (mode) {
    case 'native_live':
      return 'Live Vision';
    case 'on_demand':
      return 'On-Demand Vision';
    case 'adaptive_keyframe':
      return 'Adaptive Screen Vision';
    default:
      return 'Vision Unavailable';
  }
}

function savedAppsStorageKey(deviceId: string): string {
  return `aura:astral:allowed_apps:${deviceId || 'local'}`;
}

function savedSensitiveAppsStorageKey(deviceId: string): string {
  return `aura:astral:sensitive_apps:${deviceId || 'local'}`;
}

function savedBuiltinDenylistStorageKey(deviceId: string): string {
  return `aura:astral:builtin_denylist:${deviceId || 'local'}`;
}

function loadSavedStringList(key: string): string[] {
  if (typeof window === 'undefined' || !window.localStorage) return [];
  try {
    const raw = window.localStorage.getItem(key);
    if (!raw) return [];
    const parsed: unknown = JSON.parse(raw);
    if (!Array.isArray(parsed)) return [];
    return parsed.filter((item): item is string => typeof item === 'string' && item.trim().length > 0);
  } catch {
    return [];
  }
}

function persistSavedStringList(key: string, items: string[]) {
  if (typeof window === 'undefined' || !window.localStorage) return;
  try {
    window.localStorage.setItem(key, JSON.stringify(items));
  } catch {
    return;
  }
}

function loadSavedApps(deviceId: string): string[] {
  return loadSavedStringList(savedAppsStorageKey(deviceId));
}

function persistSavedApps(deviceId: string, apps: string[]) {
  persistSavedStringList(savedAppsStorageKey(deviceId), apps);
}

function loadSavedSensitiveApps(deviceId: string): string[] {
  return loadSavedStringList(savedSensitiveAppsStorageKey(deviceId));
}

function persistSavedSensitiveApps(deviceId: string, apps: string[]) {
  persistSavedStringList(savedSensitiveAppsStorageKey(deviceId), apps);
}

function loadSavedBuiltinDenylist(deviceId: string): boolean {
  if (typeof window === 'undefined' || !window.localStorage) return true;
  try {
    const raw = window.localStorage.getItem(savedBuiltinDenylistStorageKey(deviceId));
    if (raw === 'false') return false;
    return true;
  } catch {
    return true;
  }
}

function persistSavedBuiltinDenylist(deviceId: string, enabled: boolean) {
  if (typeof window === 'undefined' || !window.localStorage) return;
  try {
    window.localStorage.setItem(savedBuiltinDenylistStorageKey(deviceId), enabled ? 'true' : 'false');
  } catch {
    return;
  }
}

export function AuraAstralSettingsScreen({
  client,
  doc,
  deviceId = '',
  onApplyPatch,
  onOpenModels,
  onNotice,
}: AuraAstralSettingsScreenProps) {
  const isDesktop = client.bridge.mode === 'tauri';
  const [status, setStatus] = useState<AstralPermissionStatus | null>(null);
  const [apps, setApps] = useState<AstralRunningApp[]>([]);
  const [selectedAppIds, setSelectedAppIds] = useState<string[]>(() => loadSavedApps(deviceId));
  const [sensitiveAppIds, setSensitiveAppIds] = useState<string[]>(() => loadSavedSensitiveApps(deviceId));
  const [builtinDenylistEnabled, setBuiltinDenylistEnabled] = useState<boolean>(() =>
    loadSavedBuiltinDenylist(deviceId),
  );
  const [switchedToCloudNotice, setSwitchedToCloudNotice] = useState(false);
  const [appQuery, setAppQuery] = useState('');
  const [activeProfile, setActiveProfile] = useState<DesktopProfile | null>(null);
  const [astralProfile, setAstralProfile] = useState<AstralProfileResponse | null>(null);
  const configuredDefaultMode = readStringPath(doc?.config, ['desktop', 'astral', 'default_live_mode']);
  const [defaultLiveMode, setDefaultLiveMode] = useState<'guide' | 'copilot'>(
    configuredDefaultMode === 'copilot' ? 'copilot' : 'guide',
  );
  const [modeDirty, setModeDirty] = useState(false);

  const configuredPreset = parseGroundingPreset(
    readStringPath(doc?.config, ['desktop', 'grounding', 'preset']),
  );
  const configuredEndpoint = readStringPath(doc?.config, ['desktop', 'grounding', 'local_endpoint_url']);
  const configuredModel = readStringPath(doc?.config, ['desktop', 'grounding', 'local_model']);
  const configuredKeyRef = readStringPath(doc?.config, ['desktop', 'grounding', 'local_api_key_ref']);
  const configuredAllowLAN = readBoolPath(doc?.config, ['desktop', 'grounding', 'allow_lan_local_http']);

  const [groundingPreset, setGroundingPreset] = useState<AstralGroundingPreset>(configuredPreset);
  const [localEndpointURL, setLocalEndpointURL] = useState(configuredEndpoint || 'http://127.0.0.1:11434/v1');
  const [localModel, setLocalModel] = useState(configuredModel);
  const [localAPIKeyRef, setLocalAPIKeyRef] = useState(configuredKeyRef);
  const [allowLANLocalHTTP, setAllowLANLocalHTTP] = useState(configuredAllowLAN);
  const [groundingDirty, setGroundingDirty] = useState(false);
  const [vaultSecrets, setVaultSecrets] = useState<SecretMeta[]>([]);
  const [discoveredModels, setDiscoveredModels] = useState<AstralDiscoveredModel[]>([]);
  const [probingGrounder, setProbingGrounder] = useState(false);
  const [probeError, setProbeError] = useState<string | null>(null);
  const [probeLatencyMS, setProbeLatencyMS] = useState<number | null>(null);

  const [overlayTest, setOverlayTest] = useState<AstralOverlayExclusionResult | null>(null);
  const [loading, setLoading] = useState(isDesktop);
  const [testingOverlay, setTestingOverlay] = useState(false);
  const [enabling, setEnabling] = useState(false);
  const [savingGrounding, setSavingGrounding] = useState(false);
  const [applyingPolicy, setApplyingPolicy] = useState(false);
  const [policyNotice, setPolicyNotice] = useState<string | null>(null);
  const [errorText, setErrorText] = useState<string | null>(null);

  useEffect(() => {
    setSelectedAppIds(loadSavedApps(deviceId));
    setSensitiveAppIds(loadSavedSensitiveApps(deviceId));
    setBuiltinDenylistEnabled(loadSavedBuiltinDenylist(deviceId));
  }, [deviceId]);

  useEffect(() => {
    if (!modeDirty) {
      setDefaultLiveMode(configuredDefaultMode === 'copilot' ? 'copilot' : 'guide');
    }
  }, [configuredDefaultMode, modeDirty]);

  const showConfiguredGrounding = useCallback(() => {
    setGroundingPreset(configuredPreset);
    setLocalEndpointURL(configuredEndpoint || 'http://127.0.0.1:11434/v1');
    setLocalModel(configuredModel);
    setLocalAPIKeyRef(configuredKeyRef);
    setAllowLANLocalHTTP(configuredAllowLAN);
  }, [configuredAllowLAN, configuredEndpoint, configuredKeyRef, configuredModel, configuredPreset]);

  // Follow the config when its revision or a grounding value changes, unless the
  // owner has unsaved edits. Saving alone must not copy it back: while a restart is
  // pending this screen has not read the new config yet. Done while rendering, so
  // no click can land between a new config and the form showing it.
  const configRead = JSON.stringify([
    doc?.active_revision,
    configuredPreset,
    configuredEndpoint,
    configuredModel,
    configuredKeyRef,
    configuredAllowLAN,
  ]);
  const [shownConfigRead, setShownConfigRead] = useState(configRead);
  if (configRead !== shownConfigRead) {
    setShownConfigRead(configRead);
    if (!groundingDirty) showConfiguredGrounding();
  }

  useEffect(() => {
    let active = true;
    client
      .getAstralProfile()
      .then((prof) => {
        if (active) setAstralProfile(prof);
      })
      .catch(() => {
        if (active) setAstralProfile(null);
      });
    client
      .listSecrets()
      .then((secrets) => {
        if (active) setVaultSecrets(Array.isArray(secrets) ? secrets : []);
      })
      .catch(() => {
        if (active) setVaultSecrets([]);
      });
    return () => {
      active = false;
    };
  }, [client]);

  const loadDesktopState = useCallback(
    async (silent = false) => {
      if (!isDesktop) {
        setLoading(false);
        return;
      }
      if (!silent) {
        setLoading(true);
      }
      setErrorText(null);
      try {
        const [permStatus, runningApps, resolvedProfile, profiles, roleSnapshot] = await Promise.all([
          client.bridge.getAstralPermissionStatus
            ? client.bridge.getAstralPermissionStatus()
            : Promise.resolve(null),
          client.bridge.listAstralRunningApps
            ? client.bridge.listAstralRunningApps()
            : Promise.resolve([]),
          client.bridge.getActiveProfile
            ? client.bridge.getActiveProfile().catch(() => null)
            : Promise.resolve(null),
          client.bridge.listProfiles ? client.bridge.listProfiles().catch(() => []) : Promise.resolve([]),
          client.bridge.getDeviceRoleConfig
            ? client.bridge.getDeviceRoleConfig().catch(() => null)
            : Promise.resolve(null),
        ]);
        setStatus(permStatus);
        setApps(runningApps || []);
        const matchedByRole = roleSnapshot?.profile_id
          ? (profiles || []).find((p) => p.id === roleSnapshot.profile_id) || null
          : null;
        const currentProfile =
          resolvedProfile || matchedByRole || (profiles && profiles.length > 0 ? profiles[0] : null);
        setActiveProfile(
          currentProfile && roleSnapshot?.device_role
            ? { ...currentProfile, device_role: roleSnapshot.device_role }
            : currentProfile,
        );
      } catch (err) {
        setErrorText(
          err instanceof Error ? err.message : 'Unable to check screen permissions on this computer.',
        );
      } finally {
        if (!silent) {
          setLoading(false);
        }
      }
    },
    [client.bridge, isDesktop],
  );

  useEffect(() => {
    void loadDesktopState(false);
  }, [loadDesktopState]);

  const isWebBrowser = !isDesktop;
  const isRemoteCompanion =
    isDesktop &&
    !loading &&
    (activeProfile?.mode === 'remote' || activeProfile?.device_role === 'executor_node');
  const controlsLocked = isWebBrowser || isRemoteCompanion;

  const allPermissionsGranted = Boolean(
    status &&
      status.screen_recording_granted &&
      status.accessibility_granted &&
      status.input_monitoring_granted,
  );

  useEffect(() => {
    if (!isDesktop || controlsLocked || allPermissionsGranted) {
      return;
    }
    const interval = window.setInterval(() => {
      void loadDesktopState(true);
    }, 3000);
    return () => window.clearInterval(interval);
  }, [allPermissionsGranted, controlsLocked, isDesktop, loadDesktopState]);

  const checklist: PermissionChecklistItem[] = useMemo(
    () => [
      {
        kind: 'screen_recording',
        title: 'See your screen',
        description: 'Allows Aura to see the apps you choose while automatically hiding passwords.',
        granted: Boolean(status?.screen_recording_granted),
      },
      {
        kind: 'accessibility',
        title: 'Read app buttons',
        description: 'Helps Aura recognize buttons, menus, and text fields accurately.',
        granted: Boolean(status?.accessibility_granted),
      },
      {
        kind: 'input_monitoring',
        title: 'Control mouse & keyboard',
        description: 'Needed for Co-Pilot actions and instant stop when you move your mouse or type.',
        granted: Boolean(status?.input_monitoring_granted),
        optionalForGuide: true,
      },
    ],
    [status],
  );

  const filteredApps = useMemo(() => {
    const q = appQuery.trim().toLowerCase();
    if (!q) return apps;
    return apps.filter((app) => app.display_name.toLowerCase().includes(q));
  }, [appQuery, apps]);

  const desktopEnabled = readBoolPath(doc?.config, ['desktop', 'enabled']);
  const liveNodeEnabled = readBoolPath(doc?.config, ['desktop', 'live_node', 'enabled']);
  const visionEnabled = readBoolPath(doc?.config, ['talk', 'realtime', 'vision_enabled']);
  const astralAlreadyEnabled = desktopEnabled && liveNodeEnabled && visionEnabled;

  const handleToggleApp = (appId: string) => {
    setSelectedAppIds((prev) => {
      const adding = !prev.includes(appId);
      const next = adding ? [...prev, appId] : prev.filter((id) => id !== appId);
      persistSavedApps(deviceId, next);
      if (adding) {
        setSensitiveAppIds((prevSensitive) => {
          if (!prevSensitive.includes(appId)) return prevSensitive;
          const nextSensitive = prevSensitive.filter((id) => id !== appId);
          persistSavedSensitiveApps(deviceId, nextSensitive);
          return nextSensitive;
        });
      }
      return next;
    });
  };

  const handleToggleSensitiveApp = (appId: string) => {
    setSensitiveAppIds((prev) => {
      const adding = !prev.includes(appId);
      const next = adding ? [...prev, appId] : prev.filter((id) => id !== appId);
      persistSavedSensitiveApps(deviceId, next);
      if (adding) {
        setSelectedAppIds((prevAllowed) => {
          if (!prevAllowed.includes(appId)) return prevAllowed;
          const nextAllowed = prevAllowed.filter((id) => id !== appId);
          persistSavedApps(deviceId, nextAllowed);
          return nextAllowed;
        });
      }
      return next;
    });
  };

  const handleToggleBuiltinDenylist = (enabled: boolean) => {
    setBuiltinDenylistEnabled(enabled);
    persistSavedBuiltinDenylist(deviceId, enabled);
  };

  const handleOpenSettings = async (permission: AstralPermissionKind) => {
    if (!client.bridge.openAstralPermissionSettings) return;
    setErrorText(null);
    try {
      await client.bridge.openAstralPermissionSettings(permission);
    } catch (err) {
      setErrorText(
        err instanceof Error ? err.message : 'Unable to open System Settings automatically.',
      );
    }
  };

  const handleTestOverlay = async () => {
    if (!client.bridge.testAstralOverlayExclusion) return;
    setTestingOverlay(true);
    setErrorText(null);
    try {
      const result = await client.bridge.testAstralOverlayExclusion();
      setOverlayTest(result);
    } catch (err) {
      setErrorText(err instanceof Error ? err.message : 'Overlay privacy check failed.');
    } finally {
      setTestingOverlay(false);
    }
  };

  const handleProbeGrounder = async () => {
    setProbingGrounder(true);
    setProbeError(null);
    setProbeLatencyMS(null);
    setSwitchedToCloudNotice(false);
    try {
      const res = await client.probeAstralGrounder({
        endpoint_url: localEndpointURL.trim(),
        allow_lan_local_http: allowLANLocalHTTP,
        api_key_ref: localAPIKeyRef || undefined,
      });
      setProbeLatencyMS(res.latency_ms);
      const models = Array.isArray(res.discovered_models) ? res.discovered_models : [];
      setDiscoveredModels(models);
      if (models.length === 0) {
        setLocalModel('');
        setProbeError(
          'Connected, but no models are loaded on this server yet. Pull a vision model like Qwen3-VL or UI-TARS, or switch to Cloud Live.',
        );
      } else if (!localModel || !models.some((m) => m.id === localModel)) {
        const preferred = models.find((m) => m.vision_capable) || models[0];
        setLocalModel(preferred.id);
        setGroundingDirty(true);
      }
    } catch (err) {
      setDiscoveredModels([]);
      setProbeError(
        err instanceof Error
          ? err.message
          : 'Could not reach your local vision server. Check that Ollama, MLX, or vLLM is running, or switch to Cloud Live.',
      );
    } finally {
      setProbingGrounder(false);
    }
  };

  const handleSwitchToCloudLive = () => {
    const needsSave = configuredPreset !== 'cloud_live';
    setGroundingDirty(needsSave);
    if (!needsSave) showConfiguredGrounding();
    setGroundingPreset('cloud_live');
    setProbeError(null);
    setProbeLatencyMS(null);
    setSwitchedToCloudNotice(needsSave);
  };

  const buildGroundingPatch = (): Record<string, unknown> | null => {
    if (groundingPreset === 'cloud_live' && !groundingDirty) {
      return null;
    }
    if (groundingPreset === 'cloud_live') {
      return {
        preset: 'cloud_live',
      };
    }
    return {
      preset: groundingPreset,
      local_endpoint_url: localEndpointURL.trim(),
      local_model: localModel.trim(),
      allow_lan_local_http: allowLANLocalHTTP,
      local_api_key_ref: localAPIKeyRef,
    };
  };

  const handleSaveGroundingOnly = async () => {
    if (savingGrounding || !doc) return;
    if (groundingPreset !== 'cloud_live' && (!localEndpointURL.trim() || !localModel.trim())) {
      setProbeError('Test your local server and choose a vision model first, or switch to Cloud Live.');
      return;
    }
    setSavingGrounding(true);
    setErrorText(null);
    try {
      const groundingPatch = buildGroundingPatch() || { preset: groundingPreset };
      const applied = await onApplyPatch(
        { desktop: { grounding: groundingPatch } },
        'Update Aura Astral visual grounding settings',
      );
      if (applied) {
        setGroundingDirty(false);
        setSwitchedToCloudNotice(false);
        setPolicyNotice('Visual grounding settings saved.');
      }
    } catch (err) {
      setErrorText(err instanceof Error ? err.message : 'Could not save visual grounding settings.');
    } finally {
      setSavingGrounding(false);
    }
  };

  const submitAllowedAppsPolicy = useCallback(
    async (allowedApps: string[]) => {
      if (!deviceId || allowedApps.length === 0) return;
      const resp = await client.requestDesktopNodePolicy(deviceId, {
        allowed_apps: allowedApps,
        sensitive_apps: sensitiveAppIds,
        builtin_denylist_enabled: builtinDenylistEnabled,
        require_screen_unlocked: true,
      });
      if (resp.state === 'pending_approval') {
        setPolicyNotice(
          'Allowed apps and Privacy Shield saved. Confirm the pending desktop trust prompt in Inbox to finish activating live control.',
        );
      } else {
        setPolicyNotice('Allowed apps and Privacy Shield updated for this computer.');
      }
    },
    [builtinDenylistEnabled, client, deviceId, sensitiveAppIds],
  );

  const handleApplyAllowedApps = async () => {
    if (controlsLocked || applyingPolicy || !deviceId || selectedAppIds.length === 0) return;
    setApplyingPolicy(true);
    setErrorText(null);
    setPolicyNotice(null);
    try {
      await submitAllowedAppsPolicy([...selectedAppIds]);
    } catch (err) {
      setErrorText(
        err instanceof Error ? err.message : 'Could not update allowed apps for this computer.',
      );
    } finally {
      setApplyingPolicy(false);
    }
  };

  const handleEnableAstral = async () => {
    if (controlsLocked || enabling || !doc || selectedAppIds.length === 0) return;
    if (groundingPreset !== 'cloud_live' && (!localEndpointURL.trim() || !localModel.trim())) {
      setProbeError('Test your local server and choose a vision model first, or switch to Cloud Live.');
      return;
    }
    setEnabling(true);
    setErrorText(null);
    setPolicyNotice(null);
    onNotice?.(null);
    const allowedApps = [...selectedAppIds];
    persistSavedApps(deviceId, allowedApps);
    let committedLive = false;
    try {
      const desktopPatch: Record<string, unknown> = {
        enabled: true,
        live_node: {
          enabled: true,
        },
        astral: {
          default_live_mode: defaultLiveMode,
        },
      };
      const groundingPatch = buildGroundingPatch();
      if (groundingPatch) {
        desktopPatch.grounding = groundingPatch;
      }
      const applied = await onApplyPatch(
        {
          desktop: desktopPatch,
          talk: {
            realtime: {
              vision_enabled: true,
            },
          },
        },
        'Enable Aura Astral live screen guidance and co-pilot',
        async () => {
          committedLive = true;
          await submitAllowedAppsPolicy(allowedApps);
        },
      );
      if (applied && !committedLive && deviceId && allowedApps.length > 0) {
        setPolicyNotice(
          'Aura Astral is enabled and Aura is restarting. Your selected apps are saved — once Aura reconnects, click "Save Allowed Apps" below to finish applying them.',
        );
      }
    } catch (err) {
      setErrorText(err instanceof Error ? err.message : 'Could not enable Aura Astral.');
    } finally {
      setEnabling(false);
    }
  };

  const canEnable = !controlsLocked && !enabling && doc !== null && selectedAppIds.length > 0;

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 18 }} data-testid="aura-astral-settings">
      {isWebBrowser ? (
        <div className="banner banner-warn" role="status" data-testid="astral-desktop-app-notice">
          <div className="row-actions" style={{ alignItems: 'flex-start', gap: 10 }}>
            <MonitorSmartphoneIcon size={18} />
            <div>
              <strong>Aura Desktop App Required</strong>
              <p style={{ margin: '4px 0 0', fontSize: 13 }}>
                Live screen guidance and Co-Pilot control run natively inside the Aura Desktop app. Open
                Settings → Aura Astral in Aura Desktop to set up permissions on this computer.
              </p>
            </div>
          </div>
        </div>
      ) : null}

      {isRemoteCompanion ? (
        <div className="banner banner-warn" role="status" data-testid="astral-companion-notice">
          <div className="row-actions" style={{ alignItems: 'flex-start', gap: 10 }}>
            <MonitorSmartphoneIcon size={18} />
            <div>
              <strong>Local Engine or Hybrid Sync Required</strong>
              <p style={{ margin: '4px 0 0', fontSize: 13 }}>
                Live screen control on remote servers arrives in a future update — switch to Local Engine or
                Hybrid Sync mode in Aura Desktop to use Aura Astral today.
              </p>
            </div>
          </div>
        </div>
      ) : null}

      {policyNotice ? (
        <div className="banner banner-success" role="status" data-testid="astral-policy-notice">
          <span>{policyNotice}</span>
          <button type="button" className="btn btn-ghost btn-sm" onClick={() => setPolicyNotice(null)}>
            Dismiss
          </button>
        </div>
      ) : null}

      {errorText ? (
        <div className="banner banner-danger" role="alert">
          <div className="row-actions" style={{ gap: 8 }}>
            <AlertTriangleIcon size={16} />
            <span>{errorText}</span>
          </div>
          <button type="button" className="btn btn-ghost btn-sm" onClick={() => setErrorText(null)}>
            Dismiss
          </button>
        </div>
      ) : null}

      <div className="card" data-testid="astral-permissions-card">
        <div className="card-header">
          <div>
            <h2 className="card-title">1. Computer Permissions</h2>
            <p className="card-subtitle">
              Grant permissions so Aura can see selected apps, highlight buttons in Guide mode, and assist in
              Co-Pilot mode.
            </p>
          </div>
          <button
            type="button"
            className="btn btn-sm"
            onClick={() => void loadDesktopState(false)}
            disabled={loading || !isDesktop}
          >
            <RefreshIcon size={14} />
            <span>Check Again</span>
          </button>
        </div>

        <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }}>
          {checklist.map((item) => (
            <div
              key={item.kind}
              data-testid={`astral-perm-${item.kind}`}
              style={{
                display: 'flex',
                alignItems: 'center',
                justifyContent: 'space-between',
                gap: 12,
                padding: '10px 12px',
                borderRadius: 10,
                border: '1px solid var(--border)',
              }}
            >
              <div>
                <div className="row-actions" style={{ gap: 8 }}>
                  <strong>{item.title}</strong>
                  <span className={`badge ${item.granted ? 'badge-success' : 'badge-warn'}`}>
                    {item.granted ? 'Ready' : item.optionalForGuide ? 'Needed for Co-Pilot' : 'Action needed'}
                  </span>
                </div>
                <p className="card-subtitle" style={{ marginTop: 4 }}>
                  {item.description}
                </p>
              </div>
              {!item.granted ? (
                <button
                  type="button"
                  className="btn btn-sm"
                  disabled={controlsLocked}
                  onClick={() => void handleOpenSettings(item.kind)}
                >
                  Open System Settings
                </button>
              ) : null}
            </div>
          ))}
        </div>

        {status && !status.physical_mouse_hook_supported ? (
          <p className="card-subtitle" style={{ marginTop: 12 }} data-testid="astral-wayland-note">
            On this display session, press <strong>Ctrl+Alt+Esc</strong> at any time to stop Aura immediately.
          </p>
        ) : null}
      </div>

      <div className="card" data-testid="astral-apps-card">
        <div className="card-header">
          <div>
            <h2 className="card-title">2. Choose Allowed Apps &amp; Privacy Shield</h2>
            <p className="card-subtitle">
              Pick the apps Aura is allowed to see and help with. Everything else stays automatically masked.
            </p>
          </div>
          <div className="row-actions" style={{ gap: 8 }}>
            <span className="badge">{selectedAppIds.length} selected</span>
            <button
              type="button"
              className="btn btn-sm"
              onClick={() => void loadDesktopState(false)}
              disabled={loading || controlsLocked}
            >
              <RefreshIcon size={14} />
              <span>Refresh Apps</span>
            </button>
          </div>
        </div>

        <div className="field" style={{ marginBottom: 12 }}>
          <label className="field-label" htmlFor="astral-app-search">
            Filter running apps
          </label>
          <input
            id="astral-app-search"
            type="search"
            className="input"
            placeholder="Search open apps..."
            value={appQuery}
            onChange={(e) => setAppQuery(e.target.value)}
            disabled={controlsLocked}
          />
        </div>

        {filteredApps.length === 0 ? (
          <p className="card-subtitle" data-testid="astral-apps-empty">
            {controlsLocked
              ? 'Open Aura Desktop in Local Engine or Hybrid Sync mode to choose apps on this computer.'
              : 'No matching open apps found. Open the apps you want Aura to help with, then click Refresh Apps.'}
          </p>
        ) : (
          <div
            style={{ display: 'flex', flexWrap: 'wrap', gap: 8 }}
            role="group"
            aria-label="Running apps"
            data-testid="astral-apps-list"
          >
            {filteredApps.map((app) => {
              const selected = selectedAppIds.includes(app.app_id);
              return (
                <button
                  key={app.app_id}
                  type="button"
                  className={`btn btn-sm ${selected ? 'btn-primary' : ''}`}
                  aria-pressed={selected}
                  disabled={controlsLocked}
                  onClick={() => handleToggleApp(app.app_id)}
                >
                  {app.display_name}
                </button>
              );
            })}
          </div>
        )}

        <div
          style={{
            marginTop: 16,
            paddingTop: 14,
            borderTop: '1px solid var(--border)',
            display: 'flex',
            flexDirection: 'column',
            gap: 10,
          }}
          data-testid="astral-privacy-shield-section"
        >
          <label
            style={{ display: 'flex', alignItems: 'center', gap: 8, cursor: controlsLocked ? 'default' : 'pointer' }}
          >
            <input
              type="checkbox"
              checked={builtinDenylistEnabled}
              disabled={controlsLocked}
              onChange={(e) => handleToggleBuiltinDenylist(e.target.checked)}
            />
            <span>
              <strong>Automatic password manager &amp; incognito shield</strong> (recommended)
            </span>
          </label>
          <p className="card-subtitle" style={{ margin: 0 }}>
            {builtinDenylistEnabled
              ? '1Password, Bitwarden, KeePassXC, OS Keychain, and private/incognito windows are painted black before encoding.'
              : 'Warning: Turning off the built-in shield requires fresh security confirmation and stops automatic password manager masking.'}
          </p>
          {apps.length > 0 ? (
            <div>
              <span className="field-label">Always-masked private apps (optional)</span>
              <p className="card-subtitle" style={{ margin: '2px 0 6px' }}>
                Unchecked apps above are already hidden; pinning an app here guarantees it can never be allowed or unmasked.
              </p>
              <div style={{ display: 'flex', flexWrap: 'wrap', gap: 6, marginTop: 6 }}>
                {apps.map((app) => {
                  const masked = sensitiveAppIds.includes(app.app_id);
                  return (
                    <button
                      key={`mask-${app.app_id}`}
                      type="button"
                      className={`btn btn-sm ${masked ? 'btn-danger' : ''}`}
                      aria-pressed={masked}
                      disabled={controlsLocked}
                      onClick={() => handleToggleSensitiveApp(app.app_id)}
                    >
                      {masked ? `Masked: ${app.display_name}` : `Mask ${app.display_name}`}
                    </button>
                  );
                })}
              </div>
            </div>
          ) : null}
          {astralAlreadyEnabled && deviceId && selectedAppIds.length > 0 ? (
            <div className="row-actions" style={{ justifyContent: 'flex-end', marginTop: 6 }}>
              <button
                type="button"
                className="btn btn-sm btn-primary"
                disabled={controlsLocked || applyingPolicy}
                onClick={() => void handleApplyAllowedApps()}
                data-testid="astral-save-apps-privacy-btn"
              >
                {applyingPolicy ? 'Saving...' : 'Save Apps & Privacy Shield'}
              </button>
            </div>
          ) : null}
        </div>
      </div>

      <div className="card" data-testid="astral-overlay-test-card">
        <div className="card-header">
          <div>
            <h2 className="card-title">3. Verify Privacy Overlay</h2>
            <p className="card-subtitle">
              Check that Aura&apos;s on-screen highlights and cursor stay hidden from screen captures.
            </p>
          </div>
          <button
            type="button"
            className="btn btn-sm"
            onClick={() => void handleTestOverlay()}
            disabled={controlsLocked || testingOverlay}
          >
            <ShieldLockIcon size={14} />
            <span>{testingOverlay ? 'Testing...' : 'Test Overlay'}</span>
          </button>
        </div>

        {overlayTest ? (
          <div
            className={`banner ${overlayTest.overlay_excluded ? 'banner-success' : 'banner-warn'}`}
            role="status"
            data-testid="astral-overlay-test-result"
          >
            <span>{overlayTest.detail}</span>
          </div>
        ) : null}
      </div>

      {astralProfile ? (
        <div className="card" data-testid="astral-ai-profile-card">
          <div className="card-header">
            <div>
              <h2 className="card-title">Live AI Profile</h2>
              <p className="card-subtitle" data-testid="astral-ai-profile-label">
                {astralProfile.display_label}
              </p>
            </div>
            <div className="row-actions" style={{ gap: 6, flexWrap: 'wrap' }}>
              {astralProfile.transport === 'unavailable' ? (
                <span className="badge badge-warn">Setup needed</span>
              ) : (
                <>
                  <span className="badge">{voiceModeLabel(astralProfile.voice_mode)}</span>
                  <span className="badge">{visionModeLabel(astralProfile.vision_mode)}</span>
                  {astralProfile.zero_gpu_ready ? (
                    <span className="badge badge-success">No GPU required</span>
                  ) : null}
                </>
              )}
            </div>
          </div>
          {astralProfile.remediation ? (
            <div
              className="banner banner-warn"
              role="status"
              data-testid="astral-ai-profile-remediation"
              style={{ justifyContent: 'space-between', alignItems: 'center', gap: 10, flexWrap: 'wrap' }}
            >
              <span>{astralProfile.remediation}</span>
              {onOpenModels ? (
                <button type="button" className="btn btn-sm" onClick={onOpenModels}>
                  Open Models &amp; Budget
                </button>
              ) : null}
            </div>
          ) : null}
        </div>
      ) : null}

      <div className="card" data-testid="astral-grounding-card">
        <div className="card-header">
          <div>
            <h2 className="card-title">Visual Grounding &amp; Local Privacy Mode</h2>
            <p className="card-subtitle">
              Choose how Aura locates buttons inside custom canvases like Figma, CAD, or PDF viewers.
            </p>
          </div>
        </div>

        <div
          style={{ display: 'grid', gridTemplateColumns: 'repeat(auto-fit, minmax(210px, 1fr))', gap: 10 }}
          role="group"
          aria-label="Visual grounding presets"
        >
          {GROUNDING_PRESETS.map((preset) => {
            const active = groundingPreset === preset.id;
            return (
              <button
                key={preset.id}
                type="button"
                data-testid={`astral-grounding-preset-${preset.id}`}
                aria-pressed={active}
                onClick={() => {
                  setGroundingDirty(preset.id !== configuredPreset);
                  // Back to the saved preset: drop the edits made since.
                  if (preset.id === configuredPreset) showConfiguredGrounding();
                  setGroundingPreset(preset.id);
                  setProbeError(null);
                  setSwitchedToCloudNotice(false);
                }}
                style={{
                  textAlign: 'left',
                  padding: 12,
                  borderRadius: 10,
                  border: active ? '2px solid var(--accent)' : '1px solid var(--border)',
                  background: active ? 'var(--bg-subtle)' : 'var(--bg-surface)',
                  cursor: 'pointer',
                  display: 'flex',
                  flexDirection: 'column',
                  gap: 6,
                }}
              >
                <div className="row-actions" style={{ justifyContent: 'space-between', gap: 6 }}>
                  <strong>{preset.title}</strong>
                  <span className={`badge ${active ? 'badge-success' : ''}`}>{preset.badge}</span>
                </div>
                <span className="card-subtitle" style={{ margin: 0 }}>
                  {preset.description}
                </span>
              </button>
            );
          })}
        </div>

        {switchedToCloudNotice && groundingPreset === 'cloud_live' ? (
          <div className="banner banner-success" role="status" style={{ marginTop: 12 }}>
            <span>Switched to Cloud Live. Click Save Grounding Settings below to apply.</span>
          </div>
        ) : null}

        {groundingPreset !== 'cloud_live' ? (
          <div
            style={{
              marginTop: 14,
              paddingTop: 14,
              borderTop: '1px solid var(--border)',
              display: 'flex',
              flexDirection: 'column',
              gap: 12,
            }}
            data-testid="astral-local-grounder-form"
          >
            {groundingPreset === 'local_only' ? (
              <div
                className="banner"
                role="status"
                data-testid="astral-local-only-prereq-hint"
                style={{ justifyContent: 'space-between', alignItems: 'center', gap: 10, flexWrap: 'wrap' }}
              >
                <span>
                  100% Local mode also requires your main AI model in Models &amp; Budget to be local so no
                  conversation leaves your network.
                </span>
                {onOpenModels ? (
                  <button type="button" className="btn btn-sm" onClick={onOpenModels}>
                    Open Models &amp; Budget
                  </button>
                ) : null}
              </div>
            ) : null}

            <div className="field">
              <label className="field-label" htmlFor="astral-local-endpoint">
                Local or Homelab Vision Server URL
              </label>
              <div className="row-actions" style={{ gap: 8 }}>
                <input
                  id="astral-local-endpoint"
                  type="url"
                  className="input"
                  placeholder="http://127.0.0.1:11434/v1"
                  value={localEndpointURL}
                  onChange={(e) => {
                    setGroundingDirty(true);
                    setLocalEndpointURL(e.target.value);
                  }}
                />
                <button
                  type="button"
                  className="btn btn-sm"
                  disabled={probingGrounder || !localEndpointURL.trim()}
                  onClick={() => void handleProbeGrounder()}
                >
                  {probingGrounder ? 'Testing...' : 'Test & Discover Models'}
                </button>
              </div>
            </div>

            <label style={{ display: 'flex', alignItems: 'center', gap: 8, cursor: 'pointer' }}>
              <input
                type="checkbox"
                checked={allowLANLocalHTTP}
                onChange={(e) => {
                  setGroundingDirty(true);
                  setAllowLANLocalHTTP(e.target.checked);
                }}
              />
              <span>Allow home network / paired mesh server (LAN)</span>
            </label>

            <div className="field">
              <label className="field-label" htmlFor="astral-grounder-vault-key">
                Server API Key (optional, from Secrets Vault)
              </label>
              <select
                id="astral-grounder-vault-key"
                className="input"
                value={localAPIKeyRef}
                onChange={(e) => {
                  setGroundingDirty(true);
                  setLocalAPIKeyRef(e.target.value);
                }}
              >
                <option value="">None (no API key needed)</option>
                {vaultSecrets.map((sec) => {
                  const refVal = `vault://${sec.name}`;
                  return (
                    <option key={sec.name} value={refVal}>
                      {sec.name}
                    </option>
                  );
                })}
              </select>
              {vaultSecrets.length === 0 ? (
                <p className="card-subtitle" style={{ margin: '4px 0 0' }}>
                  No keys saved yet. Leave as None for local Ollama or MLX, or add a server key in Settings
                  &rarr; Secrets Vault.
                </p>
              ) : null}
            </div>

            {probeLatencyMS !== null && discoveredModels.length > 0 ? (
              <div className="banner banner-success" role="status" data-testid="astral-grounder-probe-ok">
                <span>
                  Connected to local vision server in {probeLatencyMS} ms ({discoveredModels.length} model
                  {discoveredModels.length === 1 ? '' : 's'} found).
                </span>
              </div>
            ) : null}

            {discoveredModels.length > 0 ? (
              <div className="field" data-testid="astral-grounder-model-picker">
                <label className="field-label" htmlFor="astral-local-model-select">
                  Choose Vision Model
                </label>
                <select
                  id="astral-local-model-select"
                  className="input"
                  value={localModel}
                  onChange={(e) => {
                    setGroundingDirty(true);
                    setLocalModel(e.target.value);
                  }}
                >
                  <option value="">Select a discovered model...</option>
                  {discoveredModels.map((m) => (
                    <option key={m.id} value={m.id}>
                      {m.label}
                      {m.vision_capable ? ' (Vision recommended)' : ''}
                    </option>
                  ))}
                </select>
              </div>
            ) : localModel ? (
              <div className="banner" role="status" data-testid="astral-saved-grounder-model">
                <span>
                  Saved vision model: <strong>{localModel}</strong>. Click Test &amp; Discover Models to verify
                  or switch models.
                </span>
              </div>
            ) : null}

            {probeError ? (
              <div
                className="banner banner-warn"
                role="alert"
                data-testid="astral-grounder-probe-error"
                style={{ justifyContent: 'space-between', alignItems: 'center', gap: 10, flexWrap: 'wrap' }}
              >
                <span>{probeError}</span>
                <button
                  type="button"
                  className="btn btn-sm btn-primary"
                  onClick={handleSwitchToCloudLive}
                >
                  Switch to Cloud Live
                </button>
              </div>
            ) : null}
          </div>
        ) : null}

        {groundingDirty && doc ? (
          <div className="row-actions" style={{ justifyContent: 'flex-end', marginTop: 12 }}>
            <button
              type="button"
              className="btn btn-sm btn-primary"
              disabled={savingGrounding}
              onClick={() => void handleSaveGroundingOnly()}
            >
              {savingGrounding ? 'Saving...' : 'Save Grounding Settings'}
            </button>
          </div>
        ) : null}
      </div>

      <div className="card" data-testid="astral-enable-card">
        <div className="card-header">
          <div>
            <h2 className="card-title">4. Turn On Aura Astral</h2>
            <p className="card-subtitle">
              Enables live screen vision, local screen guidance, and your selected app allowlist in one step.
            </p>
          </div>
          <span className={`badge ${astralAlreadyEnabled ? 'badge-success' : ''}`}>
            {astralAlreadyEnabled ? 'Enabled' : 'Off'}
          </span>
        </div>

        <div className="field" style={{ marginBottom: 14 }}>
          <span className="field-label">Default live session mode</span>
          <div className="row-actions" role="group" aria-label="Default live session mode" style={{ gap: 8 }}>
            <button
              type="button"
              className={`btn btn-sm ${defaultLiveMode === 'guide' ? 'btn-primary' : ''}`}
              aria-pressed={defaultLiveMode === 'guide'}
              disabled={controlsLocked}
              onClick={() => {
                setModeDirty(true);
                setDefaultLiveMode('guide');
              }}
            >
              Guide (Read-Only)
            </button>
            <button
              type="button"
              className={`btn btn-sm ${defaultLiveMode === 'copilot' ? 'btn-primary' : ''}`}
              aria-pressed={defaultLiveMode === 'copilot'}
              disabled={controlsLocked}
              onClick={() => {
                setModeDirty(true);
                setDefaultLiveMode('copilot');
              }}
            >
              Co-Pilot (Interactive)
            </button>
          </div>
          <p className="card-subtitle" style={{ marginTop: 6 }}>
            Guide highlights buttons on your screen without touching mouse or keyboard; Co-Pilot can act inside
            your allowed apps and stops the instant you move your mouse or type.
          </p>
          {defaultLiveMode === 'copilot' && status && !status.input_monitoring_granted ? (
            <p className="card-subtitle" style={{ marginTop: 4 }} data-testid="astral-copilot-perm-hint">
              Grant <strong>Control mouse &amp; keyboard</strong> in Step 1 above before starting a Co-Pilot
              session.
            </p>
          ) : null}
        </div>

        <div
          className="row-actions"
          style={{ justifyContent: 'space-between', alignItems: 'center', flexWrap: 'wrap', gap: 10 }}
        >
          <span className="card-subtitle">
            {selectedAppIds.length === 0 && !controlsLocked
              ? 'Choose at least one app in Step 2 before turning on Aura Astral.'
              : 'Passwords and private apps are always masked before any screenshot leaves your computer.'}
          </span>
          <div className="row-actions" style={{ gap: 8 }}>
            {astralAlreadyEnabled && deviceId && selectedAppIds.length > 0 ? (
              <button
                type="button"
                className="btn"
                disabled={controlsLocked || applyingPolicy}
                onClick={() => void handleApplyAllowedApps()}
              >
                {applyingPolicy ? 'Saving...' : 'Save Allowed Apps'}
              </button>
            ) : null}
            <button
              type="button"
              className="btn btn-primary"
              disabled={!canEnable}
              onClick={() => void handleEnableAstral()}
            >
              <SparklesIcon size={15} />
              <span>
                {enabling
                  ? 'Enabling...'
                  : astralAlreadyEnabled
                    ? 'Update Aura Astral'
                    : 'Enable Aura Astral'}
              </span>
            </button>
          </div>
        </div>
      </div>
    </div>
  );
}
