import { useCallback, useEffect, useState, type FormEvent } from 'react';
import type { AuraWorkspaceClient } from '../../api/client';
import type { DesktopProfile } from '../../api/types';
import {
  ArrowRightLeftIcon,
  AuraBrandMark,
  RefreshIcon,
  ServerNodeIcon,
  ShieldLockIcon,
} from '../../components/Icons';

interface DesktopProfileConnectScreenProps {
  client: AuraWorkspaceClient;
  reason?: string | null;
  onConnected: () => Promise<void>;
}

function normalizeStationUrl(raw: string): string {
  return raw.trim().replace(/\/+$/, '');
}

function buildRemoteProfileId(baseUrl: string, existingIds: Set<string>): string {
  let slug = 'station';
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
    slug = 'station';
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
    return 'Remote Station';
  }
  return 'Remote Station';
}

export function DesktopProfileConnectScreen({
  client,
  reason,
  onConnected,
}: DesktopProfileConnectScreenProps) {
  const [profiles, setProfiles] = useState<DesktopProfile[]>([]);
  const [loadingProfiles, setLoadingProfiles] = useState(true);
  const [busyProfileId, setBusyProfileId] = useState<string | null>(null);
  const [reconnecting, setReconnecting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const [pairOpen, setPairOpen] = useState(false);
  const [stationUrl, setStationUrl] = useState('');
  const [setupCode, setSetupCode] = useState('');
  const [deviceName, setDeviceName] = useState('Aura Desktop');
  const [pairing, setPairing] = useState(false);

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
      setError(err instanceof Error ? err.message : 'Unable to load desktop station profiles');
    } finally {
      setLoadingProfiles(false);
    }
  }, [client]);

  useEffect(() => {
    void loadProfiles();
  }, [loadProfiles]);

  const handleSelectProfile = async (profileId: string) => {
    setError(null);
    setBusyProfileId(profileId);
    try {
      if (client.bridge.switchProfile) {
        await client.bridge.switchProfile(profileId);
      }
      await onConnected();
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Unable to switch desktop profile');
    } finally {
      setBusyProfileId(null);
    }
  };

  const handleReconnect = async () => {
    setError(null);
    setReconnecting(true);
    try {
      await onConnected();
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Unable to reconnect to Aura Station');
    } finally {
      setReconnecting(false);
    }
  };

  const handlePairRemote = async (event: FormEvent) => {
    event.preventDefault();
    if (!client.bridge.pairRemoteStation) {
      return;
    }
    const trimmedUrl = normalizeStationUrl(stationUrl);
    const trimmedCode = setupCode.trim();
    const trimmedName = deviceName.trim() || 'Aura Desktop';
    if (!trimmedUrl || !trimmedCode) {
      return;
    }
    setError(null);
    setPairing(true);
    try {
      const existingRemote = profiles.find(
        (profile) =>
          profile.mode === 'remote' &&
          normalizeStationUrl(profile.base_url).toLowerCase() === trimmedUrl.toLowerCase(),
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
      await client.bridge.pairRemoteStation({
        profile_id: targetProfileId,
        base_url: trimmedUrl,
        setup_code: trimmedCode,
        device_name: trimmedName,
      });
      if (client.bridge.switchProfile) {
        await client.bridge.switchProfile(targetProfileId);
      }
      setSetupCode('');
      setPairOpen(false);
      await onConnected();
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to pair remote Aura Station');
    } finally {
      setPairing(false);
    }
  };

  return (
    <div className="wizard-shell">
      <div className="card wizard-card" style={{ maxWidth: 540 }} data-testid="desktop-profile-connect-screen">
        <div className="trusted-chrome-tag">
          <ShieldLockIcon size={14} />
          <span>Desktop Station Profiles · OS Keychain</span>
        </div>

        <div className="brand-mark">
          <div className="brand-glyph">
            <AuraBrandMark size={32} />
          </div>
          <div>
            <div className="brand-title">Aura Desktop</div>
            <div className="brand-sub">Switch station profiles or reconnect with OS keychain credentials</div>
          </div>
        </div>

        {reason && (
          <div className="banner" role="status" data-testid="desktop-disconnect-reason">
            <span>{reason}</span>
          </div>
        )}

        {error && (
          <div className="banner banner-danger" role="alert">
            <span>{error}</span>
          </div>
        )}

        <section style={{ display: 'flex', flexDirection: 'column', gap: 8 }} aria-label="Desktop profiles">
          <div className="row-actions" style={{ justifyContent: 'space-between' }}>
            <strong style={{ fontSize: 13.5 }}>Station Profiles</strong>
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
            <span className="field-hint">Loading saved desktop profiles…</span>
          ) : profiles.length === 0 ? (
            <span className="field-hint">No saved desktop profiles found. Reconnect or pair a Station below.</span>
          ) : (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
              {profiles.map((profile) => {
                const isBusy = busyProfileId === profile.id;
                return (
                  <div
                    key={profile.id}
                    className="row-actions"
                    style={{
                      justifyContent: 'space-between',
                      padding: '10px 12px',
                      border: '1px solid var(--border-subtle)',
                      borderRadius: 10,
                    }}
                    data-testid={`desktop-profile-row-${profile.id}`}
                  >
                    <div style={{ minWidth: 0 }}>
                      <div className="row-actions" style={{ gap: 6 }}>
                        <ServerNodeIcon size={14} />
                        <strong>{profile.name}</strong>
                        <span className="badge mono">{profile.mode}</span>
                        {profile.device_role && <span className="badge mono">{profile.device_role}</span>}
                      </div>
                      <div className="field-hint mono" style={{ marginTop: 2 }}>
                        {profile.base_url}
                      </div>
                    </div>
                    <button
                      type="button"
                      className="btn btn-primary btn-sm"
                      disabled={busyProfileId !== null || reconnecting || pairing}
                      data-testid={`switch-profile-btn-${profile.id}`}
                      onClick={() => void handleSelectProfile(profile.id)}
                    >
                      <ArrowRightLeftIcon size={14} />
                      <span>{isBusy ? 'Connecting…' : 'Connect'}</span>
                    </button>
                  </div>
                );
              })}
            </div>
          )}
        </section>

        <div className="row-actions" style={{ justifyContent: 'space-between', paddingTop: 4 }}>
          {client.bridge.pairRemoteStation ? (
            <button
              type="button"
              className="btn btn-sm"
              disabled={pairing || reconnecting || busyProfileId !== null}
              onClick={() => setPairOpen((v) => !v)}
              data-testid="toggle-desktop-pair-btn"
            >
              <span>{pairOpen ? 'Hide Remote Pairing' : 'Pair Remote Station'}</span>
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
            <span>{reconnecting ? 'Reconnecting…' : 'Reconnect Current Profile'}</span>
          </button>
        </div>

        {pairOpen && client.bridge.pairRemoteStation && (
          <form
            onSubmit={(e) => void handlePairRemote(e)}
            style={{ display: 'flex', flexDirection: 'column', gap: 10, paddingTop: 4 }}
            data-testid="desktop-pair-form"
          >
            <div className="field">
              <label className="field-label" htmlFor="desktop-pair-url">
                Station URL
              </label>
              <input
                id="desktop-pair-url"
                className="input mono"
                value={stationUrl}
                onChange={(e) => setStationUrl(e.target.value)}
                placeholder="https://aura.example.com"
                disabled={pairing}
              />
            </div>
            <div className="field">
              <label className="field-label" htmlFor="desktop-pair-code">
                Pairing Setup Code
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
                Desktop Device Name
              </label>
              <input
                id="desktop-pair-name"
                className="input"
                value={deviceName}
                onChange={(e) => setDeviceName(e.target.value)}
                disabled={pairing}
              />
            </div>
            <div className="row-actions" style={{ justifyContent: 'flex-end' }}>
              <button
                type="submit"
                className="btn btn-primary btn-sm"
                disabled={pairing || !stationUrl.trim() || !setupCode.trim()}
              >
                <span>{pairing ? 'Pairing…' : 'Pair & Connect'}</span>
              </button>
            </div>
          </form>
        )}
      </div>
    </div>
  );
}
