import { useCallback, useEffect, useMemo, useState } from 'react';
import type { AuraWorkspaceClient } from '../../api/client';
import type {
  AstralOverlayExclusionResult,
  AstralPermissionKind,
  AstralPermissionStatus,
  AstralProfileResponse,
  AstralRunningApp,
  ConfigDocumentResponse,
  DesktopProfile,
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

function loadSavedApps(deviceId: string): string[] {
  if (typeof window === 'undefined' || !window.localStorage) return [];
  try {
    const raw = window.localStorage.getItem(savedAppsStorageKey(deviceId));
    if (!raw) return [];
    const parsed: unknown = JSON.parse(raw);
    if (!Array.isArray(parsed)) return [];
    return parsed.filter((item): item is string => typeof item === 'string' && item.trim().length > 0);
  } catch {
    return [];
  }
}

function persistSavedApps(deviceId: string, apps: string[]) {
  if (typeof window === 'undefined' || !window.localStorage) return;
  try {
    window.localStorage.setItem(savedAppsStorageKey(deviceId), JSON.stringify(apps));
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
  const [appQuery, setAppQuery] = useState('');
  const [activeProfile, setActiveProfile] = useState<DesktopProfile | null>(null);
  const [astralProfile, setAstralProfile] = useState<AstralProfileResponse | null>(null);
  const configuredDefaultMode = readStringPath(doc?.config, ['desktop', 'astral', 'default_live_mode']);
  const [defaultLiveMode, setDefaultLiveMode] = useState<'guide' | 'copilot'>(
    configuredDefaultMode === 'copilot' ? 'copilot' : 'guide',
  );
  const [modeDirty, setModeDirty] = useState(false);
  const [overlayTest, setOverlayTest] = useState<AstralOverlayExclusionResult | null>(null);
  const [loading, setLoading] = useState(isDesktop);
  const [testingOverlay, setTestingOverlay] = useState(false);
  const [enabling, setEnabling] = useState(false);
  const [applyingPolicy, setApplyingPolicy] = useState(false);
  const [policyNotice, setPolicyNotice] = useState<string | null>(null);
  const [errorText, setErrorText] = useState<string | null>(null);

  useEffect(() => {
    setSelectedAppIds(loadSavedApps(deviceId));
  }, [deviceId]);

  useEffect(() => {
    if (!modeDirty) {
      setDefaultLiveMode(configuredDefaultMode === 'copilot' ? 'copilot' : 'guide');
    }
  }, [configuredDefaultMode, modeDirty]);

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
      const next = prev.includes(appId) ? prev.filter((id) => id !== appId) : [...prev, appId];
      persistSavedApps(deviceId, next);
      return next;
    });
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

  const submitAllowedAppsPolicy = useCallback(
    async (allowedApps: string[]) => {
      if (!deviceId || allowedApps.length === 0) return;
      const resp = await client.requestDesktopNodePolicy(deviceId, {
        allowed_apps: allowedApps,
        require_screen_unlocked: true,
      });
      if (resp.state === 'pending_approval') {
        setPolicyNotice(
          'Allowed apps saved. Confirm the pending desktop trust prompt in Inbox to finish activating live control.',
        );
      } else {
        setPolicyNotice('Allowed apps updated for this computer.');
      }
    },
    [client, deviceId],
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
    setEnabling(true);
    setErrorText(null);
    setPolicyNotice(null);
    onNotice?.(null);
    const allowedApps = [...selectedAppIds];
    persistSavedApps(deviceId, allowedApps);
    let committedLive = false;
    try {
      const applied = await onApplyPatch(
        {
          desktop: {
            enabled: true,
            live_node: {
              enabled: true,
            },
            astral: {
              default_live_mode: defaultLiveMode,
            },
          },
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
              className="list-row"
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
            <h2 className="card-title">2. Choose Allowed Apps</h2>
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
