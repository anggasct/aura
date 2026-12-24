import { useMemo, useState } from 'react';
import type { CatalogToolEntry, PersonaCapabilitiesCatalog } from '../../api/types';
import { FingerprintIcon, RefreshIcon } from '../../components/Icons';
import {
  PERSONA_TOOL_PRESETS,
  detectToolPreset,
  resolvePresetTools,
  type PersonaToolPresetId,
} from './personaUtils';

export interface PersonaCapabilitiesPickerProps {
  catalog: PersonaCapabilitiesCatalog | null;
  loading: boolean;
  error: string | null;
  onRetry?: () => void;
  audience: string;
  isMainBuiltin?: boolean;
  isBuiltinSpecialist?: boolean;
  toolsInherited: boolean;
  selectedTools: string[];
  selectedPlugins: string[];
  selectedKnowledge: string[];
  onChangeTools: (nextTools: string[], inherited: boolean) => void;
  onChangePlugins: (nextPlugins: string[]) => void;
  onChangeKnowledge: (nextKnowledge: string[]) => void;
  testIdPrefix?: string;
}

const CAPABILITY_LABELS: Record<string, string> = {
  'provider-search': 'Web Search',
  'public-web': 'Web Reading',
  'workspace-read': 'Read Project Files',
  'workspace-write': 'Edit Project Files',
  'exec-linux': 'Sandboxed Commands',
  'code-interpreter': 'Code Runner',
  'browser-linux': 'Headless Browser',
  'desktop-linux': 'Desktop Control',
};

function friendlyCapName(cap: string): string {
  return CAPABILITY_LABELS[cap] || cap;
}

function defaultEligibleToolNames(catalog: PersonaCapabilitiesCatalog | null, isMainBuiltin: boolean): string[] {
  return (catalog?.tools || [])
    .filter((t) => (!t.opt_in || (isMainBuiltin && t.owner_only)))
    .map((t) => t.name);
}

export function PersonaCapabilitiesPicker({
  catalog,
  loading,
  error,
  onRetry,
  audience,
  isMainBuiltin = false,
  isBuiltinSpecialist = false,
  toolsInherited,
  selectedTools,
  selectedPlugins,
  selectedKnowledge,
  onChangeTools,
  onChangePlugins,
  onChangeKnowledge,
  testIdPrefix = 'persona-cap',
}: PersonaCapabilitiesPickerProps) {
  const [query, setQuery] = useState('');
  const normalizedAudience = (audience || 'owner').toLowerCase();
  const isOwner = normalizedAudience === 'owner';
  const isPublic = normalizedAudience === 'public';
  const usesAllTools = isOwner && toolsInherited && !isBuiltinSpecialist;

  const knownToolNames = useMemo(
    () => new Set((catalog?.tools || []).map((t) => t.name)),
    [catalog],
  );

  const nonMcpSelectedTools = useMemo(
    () => selectedTools.filter((t) => !t.startsWith('mcp_') && !t.startsWith('plugin_')),
    [selectedTools],
  );
  const selectedMcpEntries = useMemo(
    () => selectedTools.filter((t) => t.startsWith('mcp_')),
    [selectedTools],
  );

  const activePreset: PersonaToolPresetId = isOwner
    ? detectToolPreset(
        nonMcpSelectedTools,
        usesAllTools && selectedMcpEntries.length === 0,
        knownToolNames,
      )
    : 'custom';

  const searchLower = query.trim().toLowerCase();

  const groupedTools = useMemo(() => {
    const tools = catalog?.tools || [];
    const groups = new Map<string, { label: string; items: CatalogToolEntry[] }>();
    for (const tool of tools) {
      if (searchLower) {
        const hay = `${tool.label} ${tool.description} ${tool.category_label} ${tool.name}`.toLowerCase();
        if (!hay.includes(searchLower)) continue;
      }
      const existing = groups.get(tool.category);
      if (existing) {
        existing.items.push(tool);
      } else {
        groups.set(tool.category, { label: tool.category_label || tool.category, items: [tool] });
      }
    }
    return Array.from(groups.entries());
  }, [catalog, searchLower]);

  const filteredPlugins = useMemo(() => {
    const list = catalog?.plugins || [];
    if (!searchLower) return list;
    return list.filter((p) => `${p.name} ${p.description} ${p.id}`.toLowerCase().includes(searchLower));
  }, [catalog, searchLower]);

  const filteredMCP = useMemo(() => {
    const list = catalog?.mcp_servers || [];
    if (!searchLower) return list;
    return list.filter((m) => `${m.name} ${m.transport}`.toLowerCase().includes(searchLower));
  }, [catalog, searchLower]);

  const filteredKnowledge = useMemo(() => {
    const list = catalog?.knowledge_collections || [];
    if (!searchLower) return list;
    return list.filter((k) => `${k.name} ${k.id}`.toLowerCase().includes(searchLower));
  }, [catalog, searchLower]);

  const applyPreset = (presetId: Exclude<PersonaToolPresetId, 'custom'>) => {
    if (presetId === 'all') {
      if (isBuiltinSpecialist) {
        const explicitAll = defaultEligibleToolNames(catalog, false);
        onChangeTools([...explicitAll, ...selectedMcpEntries], false);
        return;
      }
      onChangeTools([...selectedMcpEntries], selectedMcpEntries.length === 0);
      return;
    }
    const presetTools = resolvePresetTools(presetId, knownToolNames);
    onChangeTools([...presetTools, ...selectedMcpEntries], false);
  };

  const toggleTool = (toolName: string) => {
    if (usesAllTools) {
      const baseline = defaultEligibleToolNames(catalog, isMainBuiltin);
      const next = baseline.includes(toolName)
        ? baseline.filter((n) => n !== toolName)
        : [...baseline, toolName];
      onChangeTools([...next, ...selectedMcpEntries], false);
      return;
    }
    const exists = selectedTools.includes(toolName);
    const next = exists ? selectedTools.filter((n) => n !== toolName) : [...selectedTools, toolName];
    onChangeTools(next, false);
  };

  const toggleMcpEntry = (entry: string) => {
    const exists = selectedTools.includes(entry);
    const base = usesAllTools
      ? defaultEligibleToolNames(catalog, isMainBuiltin)
      : selectedTools;
    const next = exists ? base.filter((n) => n !== entry) : [...base, entry];
    onChangeTools(next, false);
  };

  const togglePlugin = (pluginId: string) => {
    const exists = selectedPlugins.includes(pluginId);
    onChangePlugins(exists ? selectedPlugins.filter((id) => id !== pluginId) : [...selectedPlugins, pluginId]);
  };

  const toggleKnowledge = (collectionId: string) => {
    const exists = selectedKnowledge.includes(collectionId);
    onChangeKnowledge(
      exists ? selectedKnowledge.filter((id) => id !== collectionId) : [...selectedKnowledge, collectionId],
    );
  };

  return (
    <div
      className="card card-compact"
      style={{ background: 'var(--bg-subtle)', display: 'flex', flexDirection: 'column', gap: 12 }}
      data-testid={`${testIdPrefix}-picker`}
    >
      <div className="row-actions" style={{ justifyContent: 'space-between', flexWrap: 'wrap' }}>
        <div>
          <div style={{ fontWeight: 600, fontSize: 13.5, display: 'flex', alignItems: 'center', gap: 8 }}>
            <span>
              {isOwner
                ? 'Capabilities & Tools'
                : normalizedAudience === 'trusted'
                  ? 'Trusted User Allowed Tools'
                  : 'Public User Allowed Tools'}
            </span>
            <span className="badge badge-warn">
              <FingerprintIcon size={12} /> Passkey
            </span>
          </div>
          <div className="field-hint">
            {isOwner
              ? 'Choose a quick preset or pick individual tools, plugins, MCP servers, and knowledge bases.'
              : isPublic
                ? 'Public personas only expose explicitly selected read-only tools. Plugins, MCP servers, and owner operations stay blocked.'
                : 'Trusted personas only expose the tools you explicitly allow below. Owner operations stay blocked.'}
          </div>
        </div>
        {onRetry && (
          <button
            type="button"
            className="btn btn-sm"
            onClick={onRetry}
            disabled={loading}
            aria-label="Refresh available tools"
          >
            <RefreshIcon size={13} />
            <span>{loading ? 'Loading…' : 'Refresh'}</span>
          </button>
        )}
      </div>

      {isOwner && (
        <div className="segmented" role="group" aria-label="Tool presets">
          {PERSONA_TOOL_PRESETS.map((preset) => (
            <button
              key={preset.id}
              type="button"
              className="segmented-btn"
              aria-pressed={activePreset === preset.id}
              data-testid={`${testIdPrefix}-preset-${preset.id}`}
              onClick={() => applyPreset(preset.id)}
            >
              {preset.label}
            </button>
          ))}
        </div>
      )}

      {isOwner && usesAllTools && activePreset === 'all' && (
        <div className="field-hint" data-testid={`${testIdPrefix}-all-banner`}>
          Using all built-in tools enabled on your Aura server automatically. Toggle any individual tool below to switch
          to a custom allowlist.
        </div>
      )}

      {isOwner && isBuiltinSpecialist && toolsInherited && (
        <div className="field-hint" data-testid={`${testIdPrefix}-builtin-specialist-banner`}>
          Using this built-in specialist&apos;s curated default tool set. Toggle any tool below to customize it.
        </div>
      )}

      {error && (
        <div className="banner banner-danger" role="alert">
          <span>{error}</span>
          {onRetry && (
            <button type="button" className="btn btn-sm" onClick={onRetry}>
              Retry
            </button>
          )}
        </div>
      )}

      <input
        type="search"
        className="input"
        value={query}
        onChange={(e) => setQuery(e.target.value)}
        placeholder="Search tools, plugins, MCP servers, or knowledge…"
        aria-label="Search persona capabilities"
        data-testid={`${testIdPrefix}-search`}
      />

      {loading && !catalog ? (
        <div className="field-hint">Loading available tools and integrations…</div>
      ) : (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }}>
          {groupedTools.map(([catKey, group]) => (
            <div key={catKey} style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
              <div style={{ fontWeight: 600, fontSize: 12, textTransform: 'uppercase', opacity: 0.75 }}>
                {group.label}
              </div>
              <div className="row-actions" style={{ flexWrap: 'wrap', gap: 6 }}>
                {group.items.map((tool) => {
                  const disallowed =
                    (normalizedAudience === 'trusted' && !tool.allow_trusted) ||
                    (isPublic && !tool.allow_public);
                  const checked =
                    !disallowed &&
                    ((usesAllTools && (!tool.opt_in || (isMainBuiltin && tool.owner_only))) ||
                      selectedTools.includes(tool.name));
                  const missingText =
                    tool.missing_capabilities.length > 0
                      ? `Needs ${tool.missing_capabilities.map(friendlyCapName).join(', ')}`
                      : '';
                  return (
                    <button
                      key={tool.name}
                      type="button"
                      className={`btn btn-sm ${checked ? 'btn-primary' : ''}`}
                      disabled={disallowed}
                      aria-pressed={checked}
                      title={
                        disallowed
                          ? isPublic
                            ? 'Not allowed for public personas'
                            : 'Owner-only tool'
                          : missingText
                            ? `${tool.description} (${missingText} in Settings → Security)`
                            : tool.description
                      }
                      data-testid={`${testIdPrefix}-tool-${tool.name}`}
                      onClick={() => toggleTool(tool.name)}
                    >
                      <span>{tool.label}</span>
                      {tool.risk !== 'read' && (
                        <span className="badge" style={{ marginLeft: 4, fontSize: 10 }}>
                          Approval
                        </span>
                      )}
                      {!tool.available && (
                        <span className="badge badge-warn" style={{ marginLeft: 4, fontSize: 10 }}>
                          Off on host
                        </span>
                      )}
                    </button>
                  );
                })}
              </div>
            </div>
          ))}

          <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
            <div style={{ fontWeight: 600, fontSize: 12, textTransform: 'uppercase', opacity: 0.75 }}>
              Installed Plugins
            </div>
            {isPublic ? (
              <div className="field-hint">Plugins cannot be attached to public personas.</div>
            ) : filteredPlugins.length === 0 ? (
              <div className="field-hint">No plugins installed yet. Install connectors from Plugins to attach them here.</div>
            ) : (
              <div className="row-actions" style={{ flexWrap: 'wrap', gap: 6 }}>
                {filteredPlugins.map((plug) => {
                  const active = selectedPlugins.includes(plug.id);
                  return (
                    <button
                      key={plug.id}
                      type="button"
                      className={`btn btn-sm ${active ? 'btn-primary' : ''}`}
                      aria-pressed={active}
                      title={plug.description || plug.name}
                      data-testid={`${testIdPrefix}-plugin-${plug.id}`}
                      onClick={() => togglePlugin(plug.id)}
                    >
                      <span>{plug.name}</span>
                      {!plug.enabled && (
                        <span className="badge badge-warn" style={{ marginLeft: 4, fontSize: 10 }}>
                          {plug.state}
                        </span>
                      )}
                    </button>
                  );
                })}
              </div>
            )}
          </div>

          <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
            <div style={{ fontWeight: 600, fontSize: 12, textTransform: 'uppercase', opacity: 0.75 }}>
              MCP Servers
            </div>
            {isPublic ? (
              <div className="field-hint">MCP servers cannot be attached to public personas.</div>
            ) : filteredMCP.length === 0 ? (
              <div className="field-hint">No external MCP servers configured yet.</div>
            ) : (
              <div className="row-actions" style={{ flexWrap: 'wrap', gap: 6 }}>
                {filteredMCP.map((srv) => {
                  const active = selectedTools.includes(srv.entry);
                  return (
                    <button
                      key={srv.name}
                      type="button"
                      className={`btn btn-sm ${active ? 'btn-primary' : ''}`}
                      aria-pressed={active}
                      data-testid={`${testIdPrefix}-mcp-${srv.name}`}
                      onClick={() => toggleMcpEntry(srv.entry)}
                    >
                      <span>{srv.name}</span>
                      {!srv.trusted && (
                        <span className="badge badge-warn" style={{ marginLeft: 4, fontSize: 10 }}>
                          Untrusted
                        </span>
                      )}
                    </button>
                  );
                })}
              </div>
            )}
          </div>

          <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
            <div style={{ fontWeight: 600, fontSize: 12, textTransform: 'uppercase', opacity: 0.75 }}>
              Knowledge Collections
            </div>
            {filteredKnowledge.length === 0 ? (
              <div className="field-hint">No knowledge collections added yet.</div>
            ) : (
              <div className="row-actions" style={{ flexWrap: 'wrap', gap: 6 }}>
                {filteredKnowledge.map((col) => {
                  const active = selectedKnowledge.includes(col.id);
                  return (
                    <button
                      key={col.id}
                      type="button"
                      className={`btn btn-sm ${active ? 'btn-primary' : ''}`}
                      aria-pressed={active}
                      data-testid={`${testIdPrefix}-kb-${col.id}`}
                      onClick={() => toggleKnowledge(col.id)}
                    >
                      <span>{col.name}</span>
                    </button>
                  );
                })}
              </div>
            )}
          </div>
        </div>
      )}
    </div>
  );
}
