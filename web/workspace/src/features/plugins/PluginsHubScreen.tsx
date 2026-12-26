import { useCallback, useEffect, useMemo, useState } from 'react';
import type { AuraWorkspaceClient } from '../../api/client';
import type {
  DiscoverPluginItem,
  InstalledPluginItem,
  PersonaSummary,
  PluginsCatalogResponse,
} from '../../api/types';
import {
  CheckCircleIcon,
  ChevronDownIcon,
  KeyVaultIcon,
  PlusIcon,
  PuzzleIcon,
  RefreshIcon,
  ShieldLockIcon,
} from '../../components/Icons';
import { AddMcpServerModal, type AddModalMode } from './AddMcpServerModal';
import { PluginConnectModal } from './PluginConnectModal';
import { PluginDetailsDrawer, type PluginDetailsTarget } from './PluginDetailsDrawer';
import { signAndConnectApp } from './pluginConfigHelpers';

type PluginsFilter = 'all' | 'connectors' | 'mcp' | 'skills';

interface PluginsHubScreenProps {
  client: AuraWorkspaceClient;
  personas: PersonaSummary[];
  deviceId?: string;
  onPersonasChanged?: () => Promise<void> | void;
}

function statusPillForPlugin(plugin: InstalledPluginItem): { label: string; tone: string } {
  if (plugin.pending_approval) {
    return { label: 'Needs Approval', tone: 'badge-warn' };
  }
  if (!plugin.enabled) {
    return { label: 'Disabled', tone: '' };
  }
  if (plugin.grant_status === 'partial') {
    return { label: 'Rights not all given', tone: 'badge-warn' };
  }
  switch (plugin.auth_status) {
    case 'connected':
      return { label: 'Connected', tone: 'badge-success' };
    case 'needs_login':
      return { label: 'Needs Sign-In', tone: 'badge-warn' };
    case 'needs_credentials':
      return { label: 'Needs Setup', tone: 'badge-warn' };
    case 'error':
      return { label: 'Auth Error', tone: 'badge-danger' };
    default:
      return { label: 'Active', tone: 'badge-success' };
  }
}

function unavailableLabelForReason(reason?: string): string {
  switch (reason) {
    case 'needs_linux':
      return 'Needs Linux';
    case 'needs_browser_capability':
      return 'Browser not enabled';
    case 'unsupported_platform':
      return 'Not available here';
    default:
      return 'Unavailable';
  }
}

export function PluginsHubScreen({
  client,
  personas,
  deviceId,
  onPersonasChanged,
}: PluginsHubScreenProps) {
  const [catalog, setCatalog] = useState<PluginsCatalogResponse | null>(null);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState<string | null>(null);
  const [search, setSearch] = useState('');
  const [filter, setFilter] = useState<PluginsFilter>('all');
  const [addMenuOpen, setAddMenuOpen] = useState(false);
  const [addModalMode, setAddModalMode] = useState<AddModalMode | null>(null);
  const [selectedPreset, setSelectedPreset] = useState<DiscoverPluginItem | null>(null);
  const [detailsTarget, setDetailsTarget] = useState<PluginDetailsTarget | null>(null);
  const [connectPlugin, setConnectPlugin] = useState<InstalledPluginItem | null>(null);
  const [googleSetupOpen, setGoogleSetupOpen] = useState(false);
  const [busyId, setBusyId] = useState<string | null>(null);
  const [notice, setNotice] = useState<{ kind: 'success' | 'danger'; text: string } | null>(null);
  const [showHowId, setShowHowId] = useState<string | null>(null);

  const loadCatalog = useCallback(async () => {
    setLoading(true);
    setLoadError(null);
    try {
      const next = await client.getPluginsCatalog();
      setCatalog(next);
      setDetailsTarget((prev) => {
        if (!prev) return null;
        if (prev.kind === 'plugin') {
          const refreshed = next.installed.plugins.find((p) => p.id === prev.item.id);
          return refreshed ? { kind: 'plugin', item: refreshed } : null;
        }
        const refreshed = next.installed.mcp_servers.find((m) => m.name === prev.item.name);
        return refreshed ? { kind: 'mcp', item: refreshed } : null;
      });
    } catch (err) {
      setLoadError(err instanceof Error ? err.message : 'Failed to load Plugins catalog.');
    } finally {
      setLoading(false);
    }
  }, [client]);

  useEffect(() => {
    void loadCatalog();
  }, [loadCatalog]);

  const handleUpdated = useCallback(
    async (message: string) => {
      setNotice({ kind: 'success', text: message });
      await loadCatalog();
      if (onPersonasChanged) {
        await onPersonasChanged();
      }
    },
    [loadCatalog, onPersonasChanged],
  );

  const handleAddDiscoverItem = async (item: DiscoverPluginItem) => {
    if (item.kind === 'mcp_preset') {
      setSelectedPreset(item);
      setAddModalMode('mcp');
      return;
    }
    if (item.kind === 'skill') {
      setNotice(null);
      setBusyId(`discover:${item.id}`);
      try {
        await client.executeOperation('skills.install', {
          input: { ref: item.registry_ref || item.id },
        });
        await loadCatalog();
        setNotice({
          kind: 'success',
          text: `Installed skill "${item.name}" into quarantine. Review and approve it in Settings → Tools & Extensions.`,
        });
      } catch (err) {
        setNotice({
          kind: 'danger',
          text: err instanceof Error ? err.message : `Could not install skill ${item.name}.`,
        });
      } finally {
        setBusyId(null);
      }
      return;
    }
    if (item.kind === 'connector') {
      setNotice(null);
      setBusyId(`discover:${item.id}`);
      try {
        if (item.built_in || item.install_source === 'builtin') {
          const defaultPersona = personas.find((p) => p.is_default)?.id || personas[0]?.id;
          await signAndConnectApp(
            client,
            {
              app_id: item.id,
              kind: 'builtin',
              ...(defaultPersona ? { enable_personas: [defaultPersona] } : {}),
            },
            { deviceId },
          );
          const next = await client.getPluginsCatalog();
          setCatalog(next);
          if (onPersonasChanged) {
            await onPersonasChanged();
          }
          const installed = next.installed.plugins.find((p) => p.id === item.id);
          if (installed && installed.auth_kind !== 'none' && installed.auth_status !== 'connected') {
            setNotice({
              kind: 'success',
              text: `Added ${item.name}. Complete sign-in or credentials to start using it.`,
            });
            setGoogleSetupOpen(false);
            setConnectPlugin(installed);
          } else {
            setNotice({
              kind: 'success',
              text: `Added ${item.name} and enabled it for Aura.`,
            });
            if (installed) {
              setDetailsTarget({ kind: 'plugin', item: installed });
            }
          }
          return;
        }
        await client.executeOperation('plugin.install', {
          input: { ref: item.registry_ref || item.id },
        });
        const next = await client.getPluginsCatalog();
        setCatalog(next);
        const installed = next.installed.plugins.find((p) => p.id === item.id);
        setNotice({
          kind: 'success',
          text: `Installed ${item.name} into quarantine. Review tools and approve to activate.`,
        });
        if (installed) {
          setDetailsTarget({ kind: 'plugin', item: installed });
        }
      } catch (err) {
        setNotice({
          kind: 'danger',
          text:
            err instanceof Error
              ? err.message
              : `Could not add ${item.name}. Check your connection or try again.`,
        });
      } finally {
        setBusyId(null);
      }
    }
  };

  const handleUseBuiltIn = async (plugin: InstalledPluginItem) => {
    setNotice(null);
    setBusyId(`use-builtin:${plugin.id}`);
    try {
      await signAndConnectApp(
        client,
        {
          app_id: plugin.id,
          kind: 'builtin',
          use_builtin: true,
        },
        { deviceId },
      );
      await loadCatalog();
      if (onPersonasChanged) {
        await onPersonasChanged();
      }
      setNotice({
        kind: 'success',
        text: `Switched ${plugin.name} back to Aura's built-in version.`,
      });
    } catch (err) {
      setNotice({
        kind: 'danger',
        text:
          err instanceof Error
            ? err.message
            : `Could not switch ${plugin.name} back to Aura's built-in version.`,
      });
    } finally {
      setBusyId(null);
    }
  };

  const query = search.trim().toLowerCase();

  const filteredInstalledPlugins = useMemo(() => {
    if (!catalog || (filter !== 'all' && filter !== 'connectors')) return [];
    return catalog.installed.plugins.filter(
      (p) =>
        !query ||
        p.name.toLowerCase().includes(query) ||
        p.id.toLowerCase().includes(query) ||
        p.description.toLowerCase().includes(query),
    );
  }, [catalog, filter, query]);

  const filteredInstalledMCP = useMemo(() => {
    if (!catalog || (filter !== 'all' && filter !== 'mcp')) return [];
    return catalog.installed.mcp_servers.filter(
      (m) =>
        !query ||
        m.name.toLowerCase().includes(query) ||
        m.target_summary.toLowerCase().includes(query),
    );
  }, [catalog, filter, query]);

  const filteredInstalledSkills = useMemo(() => {
    if (!catalog || (filter !== 'all' && filter !== 'skills')) return [];
    return catalog.installed.skills.filter(
      (s) =>
        !query ||
        s.name.toLowerCase().includes(query) ||
        s.description.toLowerCase().includes(query),
    );
  }, [catalog, filter, query]);

  const discoverShelves = useMemo(() => {
    if (!catalog) return [];
    const matching = catalog.discover.filter((item) => {
      if (filter === 'connectors' && item.kind !== 'connector') return false;
      if (filter === 'mcp' && item.kind !== 'mcp_preset') return false;
      if (filter === 'skills' && item.kind !== 'skill') return false;
      if (!query) return true;
      return (
        item.name.toLowerCase().includes(query) ||
        item.description.toLowerCase().includes(query) ||
        item.category_label.toLowerCase().includes(query) ||
        item.tools_preview.some((t) => t.toLowerCase().includes(query))
      );
    });
    const groups = new Map<string, { category: string; label: string; items: DiscoverPluginItem[] }>();
    for (const item of matching) {
      const existing = groups.get(item.category);
      if (existing) {
        existing.items.push(item);
      } else {
        groups.set(item.category, {
          category: item.category,
          label: item.category_label || item.category,
          items: [item],
        });
      }
    }
    return Array.from(groups.values());
  }, [catalog, filter, query]);

  const totalInstalledCount =
    filteredInstalledPlugins.length + filteredInstalledMCP.length + filteredInstalledSkills.length;

  return (
    <div
      style={{ padding: '24px 28px', maxWidth: 1080, margin: '0 auto', width: '100%' }}
      data-testid="plugins-hub-screen"
    >
      <div style={{ display: 'flex', flexDirection: 'column', gap: 20 }}>
        <div className="row-actions" style={{ justifyContent: 'space-between', alignItems: 'flex-start', flexWrap: 'wrap', gap: 12 }}>
          <div>
            <div className="row-actions" style={{ gap: 8 }}>
              <PuzzleIcon size={20} />
              <h1 style={{ margin: 0, fontSize: 22, fontWeight: 650 }}>Plugins</h1>
            </div>
            <p className="card-subtitle" style={{ marginTop: 4 }}>
              Connect Google Workspace, GitHub, CalDAV, MCP servers, and Skills to Aura — all approved and sandboxed locally.
            </p>
          </div>
          <div className="row-actions" style={{ gap: 8, position: 'relative' }}>
            <button
              type="button"
              className="btn btn-sm"
              onClick={() => void loadCatalog()}
              disabled={loading}
              data-testid="plugins-refresh-btn"
            >
              <RefreshIcon size={14} />
              <span>{loading ? 'Refreshing…' : 'Refresh'}</span>
            </button>
            <div style={{ position: 'relative' }}>
              <button
                type="button"
                className="btn btn-primary btn-sm"
                aria-expanded={addMenuOpen}
                data-testid="plugins-add-menu-btn"
                onClick={() => setAddMenuOpen((v) => !v)}
              >
                <PlusIcon size={14} />
                <span>Add</span>
                <ChevronDownIcon size={13} />
              </button>
              {addMenuOpen && (
                <div
                  className="card card-compact"
                  role="menu"
                  data-testid="plugins-add-menu"
                  style={{
                    position: 'absolute',
                    right: 0,
                    top: 'calc(100% + 6px)',
                    minWidth: 230,
                    zIndex: 40,
                    display: 'flex',
                    flexDirection: 'column',
                    gap: 4,
                    padding: 6,
                    boxShadow: '0 10px 28px rgba(0,0,0,0.28)',
                  }}
                >
                  <button
                    type="button"
                    role="menuitem"
                    className="btn btn-ghost btn-sm"
                    style={{ justifyContent: 'flex-start' }}
                    data-testid="add-menu-custom-mcp"
                    onClick={() => {
                      setAddMenuOpen(false);
                      setSelectedPreset(null);
                      setAddModalMode('mcp');
                    }}
                  >
                    Add Custom MCP Server…
                  </button>
                  <button
                    type="button"
                    role="menuitem"
                    className="btn btn-ghost btn-sm"
                    style={{ justifyContent: 'flex-start' }}
                    data-testid="add-menu-local-plugin"
                    onClick={() => {
                      setAddMenuOpen(false);
                      setSelectedPreset(null);
                      setAddModalMode('local_plugin');
                    }}
                  >
                    Install Plugin by ID…
                  </button>
                  <button
                    type="button"
                    role="menuitem"
                    className="btn btn-ghost btn-sm"
                    style={{ justifyContent: 'flex-start' }}
                    data-testid="add-menu-google-oauth"
                    onClick={() => {
                      setAddMenuOpen(false);
                      setConnectPlugin(null);
                      setGoogleSetupOpen(true);
                    }}
                  >
                    Configure Google Workspace OAuth…
                  </button>
                </div>
              )}
            </div>
          </div>
        </div>

        <div className="row-actions" style={{ justifyContent: 'space-between', flexWrap: 'wrap', gap: 10 }}>
          <input
            className="input"
            style={{ flex: '1 1 260px', maxWidth: 440 }}
            placeholder="Search connectors, MCP servers, tools, or skills…"
            aria-label="Search plugins"
            value={search}
            data-testid="plugins-search-input"
            onChange={(e) => setSearch(e.target.value)}
          />
          <div className="segmented" role="tablist" aria-label="Filter plugins by category">
            {(
              [
                { id: 'all', label: 'All' },
                { id: 'connectors', label: 'Connectors' },
                { id: 'mcp', label: 'MCP Servers' },
                { id: 'skills', label: 'Skills' },
              ] as const
            ).map((tab) => (
              <button
                key={tab.id}
                type="button"
                role="tab"
                className="segmented-btn"
                aria-selected={filter === tab.id}
                data-testid={`plugins-filter-${tab.id}`}
                onClick={() => setFilter(tab.id)}
              >
                {tab.label}
              </button>
            ))}
          </div>
        </div>

        {notice && (
          <div className={`banner ${notice.kind === 'danger' ? 'banner-danger' : 'banner-success'}`} role="status" data-testid="plugins-hub-notice">
            <span>{notice.text}</span>
            <button type="button" className="btn btn-ghost btn-sm" onClick={() => setNotice(null)}>
              Dismiss
            </button>
          </div>
        )}

        {loadError && (
          <div className="banner banner-danger" role="alert" data-testid="plugins-hub-error">
            <span>{loadError}</span>
            <button type="button" className="btn btn-sm" onClick={() => void loadCatalog()}>
              Retry
            </button>
          </div>
        )}

        {catalog?.registry_status && catalog.registry_status.enabled && !catalog.registry_status.reachable && (
          <div className="banner" role="status" data-testid="plugins-registry-offline-hint">
            <span>{catalog.registry_status.error_hint || 'Curated registry is offline; showing built-in catalog entries.'}</span>
          </div>
        )}

        {loading && !catalog ? (
          <div className="card">
            <p className="card-subtitle">Loading Plugins Hub…</p>
          </div>
        ) : catalog ? (
          <>
            <section aria-label="Your Plugins" data-testid="your-plugins-section">
              <div className="row-actions" style={{ justifyContent: 'space-between', marginBottom: 10 }}>
                <h2 style={{ margin: 0, fontSize: 15, fontWeight: 650 }}>
                  Your Plugins ({totalInstalledCount})
                </h2>
              </div>

              {totalInstalledCount === 0 ? (
                <div className="card card-compact">
                  <p className="card-subtitle" style={{ margin: 0 }}>
                    {query
                      ? 'No installed plugins match your search.'
                      : 'No plugins or MCP servers installed yet. Pick one from Discover below or click + Add.'}
                  </p>
                </div>
              ) : (
                <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
                  {filteredInstalledPlugins.map((plugin) => {
                    const pill = statusPillForPlugin(plugin);
                    return (
                      <div
                        key={plugin.id}
                        className="card card-compact"
                        data-testid={`installed-plugin-row-${plugin.id}`}
                      >
                        <div className="row-actions" style={{ justifyContent: 'space-between', flexWrap: 'wrap', gap: 10 }}>
                          <div style={{ minWidth: 0, flex: '1 1 260px' }}>
                            <div className="row-actions" style={{ gap: 8, flexWrap: 'wrap' }}>
                              <strong>{plugin.name}</strong>
                              <span className={`badge ${pill.tone}`}>{pill.label}</span>
                              {plugin.manual_override && (
                                <>
                                  <span className="badge" data-testid={`installed-plugin-override-${plugin.id}`}>
                                    Your own version
                                  </span>
                                  <button
                                    type="button"
                                    className="btn btn-ghost btn-sm"
                                    disabled={busyId !== null}
                                    data-testid={`installed-plugin-use-builtin-${plugin.id}`}
                                    onClick={() => void handleUseBuiltIn(plugin)}
                                  >
                                    {busyId === `use-builtin:${plugin.id}` ? 'Switching…' : "Use Aura's version"}
                                  </button>
                                </>
                              )}
                              {plugin.version && <span className="field-hint">v{plugin.version}</span>}
                            </div>
                            <div className="field-hint" style={{ marginTop: 2 }}>
                              {plugin.description || 'Connector plugin'}
                              {plugin.enabled_personas.length > 0 && (
                                <> · Enabled for {plugin.enabled_personas.join(', ')}</>
                              )}
                            </div>
                          </div>
                          <div className="row-actions" style={{ gap: 8 }}>
                            {plugin.pending_approval ? (
                              <button
                                type="button"
                                className="btn btn-primary btn-sm"
                                data-testid={`installed-plugin-approve-${plugin.id}`}
                                onClick={() => setDetailsTarget({ kind: 'plugin', item: plugin })}
                              >
                                Review &amp; Approve
                              </button>
                            ) : plugin.enabled && plugin.auth_kind !== 'none' && plugin.auth_status !== 'connected' ? (
                              <button
                                type="button"
                                className="btn btn-primary btn-sm"
                                data-testid={`installed-plugin-connect-${plugin.id}`}
                                onClick={() => {
                                  setGoogleSetupOpen(false);
                                  setConnectPlugin(plugin);
                                }}
                              >
                                Connect
                              </button>
                            ) : null}
                            <button
                              type="button"
                              className="btn btn-sm"
                              data-testid={`installed-plugin-details-${plugin.id}`}
                              onClick={() => setDetailsTarget({ kind: 'plugin', item: plugin })}
                            >
                              Details
                            </button>
                          </div>
                        </div>
                      </div>
                    );
                  })}

                  {filteredInstalledMCP.map((srv) => (
                    <div
                      key={srv.name}
                      className="card card-compact"
                      data-testid={`installed-mcp-row-${srv.name}`}
                    >
                      <div className="row-actions" style={{ justifyContent: 'space-between', flexWrap: 'wrap', gap: 10 }}>
                        <div style={{ minWidth: 0, flex: '1 1 260px' }}>
                          <div className="row-actions" style={{ gap: 8, flexWrap: 'wrap' }}>
                            <ShieldLockIcon size={14} />
                            <strong>{srv.name}</strong>
                            <span className={`badge ${srv.trusted ? 'badge-success' : 'badge-warn'}`}>
                              {srv.trusted ? 'Trusted' : srv.trust_state}
                            </span>
                            <span className="field-hint">MCP · {srv.transport}</span>
                          </div>
                          <div className="field-hint" style={{ marginTop: 2 }}>
                            {srv.pinned_tool_count} pinned tool{srv.pinned_tool_count === 1 ? '' : 's'}
                            {srv.enabled_personas.length > 0 && (
                              <> · Enabled for {srv.enabled_personas.join(', ')}</>
                            )}
                          </div>
                        </div>
                        <div className="row-actions" style={{ gap: 8 }}>
                          <button
                            type="button"
                            className="btn btn-sm"
                            data-testid={`installed-mcp-details-${srv.name}`}
                            onClick={() => setDetailsTarget({ kind: 'mcp', item: srv })}
                          >
                            Details
                          </button>
                        </div>
                      </div>
                    </div>
                  ))}

                  {filteredInstalledSkills.map((skill) => (
                    <div
                      key={skill.id}
                      className="card card-compact"
                      data-testid={`installed-skill-row-${skill.id}`}
                    >
                      <div className="row-actions" style={{ justifyContent: 'space-between', flexWrap: 'wrap', gap: 10 }}>
                        <div>
                          <div className="row-actions" style={{ gap: 8 }}>
                            <strong>{skill.name}</strong>
                            <span className="badge badge-success">Skill</span>
                          </div>
                          {skill.description && (
                            <div className="field-hint" style={{ marginTop: 2 }}>{skill.description}</div>
                          )}
                        </div>
                      </div>
                    </div>
                  ))}
                </div>
              )}
            </section>

            <section aria-label="Discover Plugins" data-testid="discover-plugins-section" style={{ display: 'flex', flexDirection: 'column', gap: 18 }}>
              {discoverShelves.map((shelf) => (
                <div key={shelf.category} data-testid={`discover-shelf-${shelf.category}`}>
                  <div className="row-actions" style={{ justifyContent: 'space-between', alignItems: 'center', marginBottom: 10, flexWrap: 'wrap', gap: 8 }}>
                    <div>
                      <h2 style={{ margin: 0, fontSize: 15, fontWeight: 650 }}>{shelf.label}</h2>
                      {shelf.category === 'google_workspace' && (
                        <p className="field-hint" style={{ margin: '2px 0 0' }}>
                          {catalog.google_oauth_configured
                            ? 'Shared Google OAuth credentials are configured in Vault for all 6 Google plugins.'
                            : 'Configure your Google OAuth Client ID once to connect Gmail, Drive, Calendar, Sheets, Contacts, and Tasks.'}
                        </p>
                      )}
                    </div>
                    {shelf.category === 'google_workspace' && (
                      <button
                        type="button"
                        className="btn btn-sm"
                        data-testid="google-oauth-setup-btn"
                        onClick={() => {
                          setConnectPlugin(null);
                          setGoogleSetupOpen(true);
                        }}
                      >
                        {catalog.google_oauth_configured ? (
                          <>
                            <CheckCircleIcon size={14} />
                            <span>Google OAuth Configured</span>
                          </>
                        ) : (
                          <>
                            <KeyVaultIcon size={14} />
                            <span>Set Up Google OAuth (1x)</span>
                          </>
                        )}
                      </button>
                    )}
                  </div>

                  <div
                    style={{
                      display: 'grid',
                      gridTemplateColumns: 'repeat(auto-fill, minmax(300px, 1fr))',
                      gap: 10,
                    }}
                  >
                    {shelf.items.map((item) => (
                      <div
                        key={`${item.kind}-${item.id}`}
                        className="card card-compact"
                        data-testid={`discover-card-${item.id}`}
                        style={{ display: 'flex', flexDirection: 'column', justifyContent: 'space-between', gap: 10 }}
                      >
                        <div className="row-actions" style={{ justifyContent: 'space-between', alignItems: 'flex-start', gap: 10 }}>
                          <div style={{ minWidth: 0 }}>
                            <div className="row-actions" style={{ gap: 6, flexWrap: 'wrap' }}>
                              <strong>{item.name}</strong>
                              <span className="badge">
                                {item.kind === 'mcp_preset' ? 'MCP' : item.kind === 'skill' ? 'Skill' : item.built_in ? 'Built-in' : 'Connector'}
                              </span>
                              {item.requires_managed_node && (
                                <span className="badge" data-testid={`discover-helper-runtime-${item.id}`}>
                                  Helper runtime needed ({item.helper_runtime_mb || 35} MB)
                                </span>
                              )}
                            </div>
                            <p className="field-hint" style={{ margin: '4px 0 0' }}>
                              {item.description}
                            </p>
                            {item.unconfined && item.unconfined_warning && (
                              <p className="field-hint plugin-warn-hint">
                                {item.unconfined_warning}
                              </p>
                            )}
                          </div>
                          {item.installed ? (
                            <span className="badge badge-success" data-testid={`discover-installed-${item.id}`}>
                              Added
                            </span>
                          ) : item.available === false ? (
                            <div className="row-actions plugin-unavail-actions">
                              <span className="badge badge-warn" data-testid={`discover-unavailable-${item.id}`}>
                                {unavailableLabelForReason(item.unavailable_reason)}
                              </span>
                              <button
                                type="button"
                                className="btn btn-ghost btn-sm"
                                data-testid={`discover-show-how-${item.id}`}
                                onClick={() => setShowHowId((prev) => (prev === item.id ? null : item.id))}
                              >
                                Show me how
                              </button>
                            </div>
                          ) : (
                            <button
                              type="button"
                              className="btn btn-sm"
                              disabled={busyId !== null}
                              data-testid={`discover-add-${item.id}`}
                              onClick={() => void handleAddDiscoverItem(item)}
                            >
                              <PlusIcon size={13} />
                              <span>{busyId === `discover:${item.id}` ? 'Adding…' : 'Add'}</span>
                            </button>
                          )}
                        </div>
                        {showHowId === item.id && item.available === false && (
                          <div className="field-hint plugin-how-panel" data-testid={`discover-how-panel-${item.id}`}>
                            {item.unavailable_reason === 'needs_linux'
                              ? 'Built-in apps run inside Aura’s Linux privacy sandbox. Run Aura on a Linux computer or Linux virtual machine to connect this app.'
                              : item.unavailable_reason === 'needs_browser_capability'
                                ? 'Turn on Browser in Settings → Capabilities and restart Aura to use Playwright.'
                                : 'This app’s helper runtime is currently only available on supported Linux computers.'}
                          </div>
                        )}
                        {item.tools_preview.length > 0 && (
                          <div className="row-actions" style={{ flexWrap: 'wrap', gap: 4 }}>
                            {item.tools_preview.slice(0, 4).map((t) => (
                              <span key={t} className="badge" style={{ fontSize: 11 }}>
                                {t}
                              </span>
                            ))}
                          </div>
                        )}
                      </div>
                    ))}
                  </div>
                </div>
              ))}
            </section>
          </>
        ) : null}
      </div>

      <PluginDetailsDrawer
        client={client}
        target={detailsTarget}
        personas={personas}
        deviceId={deviceId}
        onClose={() => setDetailsTarget(null)}
        onConnectPlugin={(plugin) => {
          setDetailsTarget(null);
          setGoogleSetupOpen(false);
          setConnectPlugin(plugin);
        }}
        onUpdated={handleUpdated}
      />

      <PluginConnectModal
        client={client}
        plugin={connectPlugin}
        googleSetupOnly={googleSetupOpen}
        onClose={() => {
          setConnectPlugin(null);
          setGoogleSetupOpen(false);
        }}
        onConnected={handleUpdated}
        onSecretsSaved={loadCatalog}
      />

      <AddMcpServerModal
        client={client}
        mode={addModalMode}
        preset={selectedPreset}
        personas={personas}
        onClose={() => {
          setAddModalMode(null);
          setSelectedPreset(null);
        }}
        onAdded={handleUpdated}
      />
    </div>
  );
}
