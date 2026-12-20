import { useMemo, useState } from 'react';
import type { ConfigDocumentResponse, JsonSchemaNode, PatchPlan, SecretMeta } from '../../api/types';
import { CodeIcon, DownloadIcon, GlobeIcon, LockIcon, ServerNodeIcon, UploadIcon } from '../../components/Icons';
import { PhaseProgress } from '../../components/PhaseProgress';
import {
  SchemaFormRenderer,
  buildMinimalMergePatch,
  extractBroadcastAliasOptions,
  extractModelRouteOptions,
  humanizeFieldName,
} from '../../components/SchemaFormRenderer';

interface AdvancedInspectorScreenProps {
  doc: ConfigDocumentResponse;
  schema: JsonSchemaNode | null;
  schemaETag: string | null;
  secrets?: SecretMeta[];
  onValidatePatch: (patch: Record<string, unknown>, meshScope?: 'global' | 'node_local') => Promise<PatchPlan>;
  onApplyPatch: (
    patch: Record<string, unknown>,
    reason: string,
    meshScope?: 'global' | 'node_local',
  ) => Promise<boolean | void>;
  onExportYAML: () => Promise<string>;
  onImportYAML: (yaml: string) => Promise<void>;
  onOpenSecretMigration?: () => void;
}

export function AdvancedInspectorScreen({
  doc,
  schema,
  schemaETag,
  secrets = [],
  onValidatePatch,
  onApplyPatch,
  onExportYAML,
  onImportYAML,
  onOpenSecretMigration,
}: AdvancedInspectorScreenProps) {
  const sections = useMemo(() => {
    const props = schema?.properties || {};
    return Object.entries(props).sort(([a], [b]) => a.localeCompare(b));
  }, [schema]);

  const [query, setQuery] = useState('');
  const [selectedSection, setSelectedSection] = useState<string>('');
  const [draftValues, setDraftValues] = useState<Record<string, unknown>>({});
  const [rawJsonMode, setRawJsonMode] = useState(false);
  const [rawPatchText, setRawPatchText] = useState<string | null>(null);
  const [meshScope, setMeshScope] = useState<'' | 'global' | 'node_local'>('');
  const [plan, setPlan] = useState<PatchPlan | null>(null);
  const [yamlText, setYamlText] = useState('');
  const [showYamlDrawer, setShowYamlDrawer] = useState(false);
  const [phase, setPhase] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  const filteredSections = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return sections;
    return sections.filter(
      ([name, node]) =>
        name.toLowerCase().includes(q) ||
        String(node['x-aura-group'] || '')
          .toLowerCase()
          .includes(q) ||
        String(node['x-aura-label'] || '')
          .toLowerCase()
          .includes(q),
    );
  }, [sections, query]);

  const activeSection = selectedSection || (filteredSections[0]?.[0] ?? '');
  const activeSchema = activeSection ? schema?.properties?.[activeSection] : undefined;
  const baseValue = activeSection ? doc.config[activeSection] : undefined;
  const currentValue = activeSection && activeSection in draftValues ? draftValues[activeSection] : baseValue;
  const isTier3 = activeSchema?.['x-aura-tier'] === 3;

  const modelRoutes = useMemo(() => extractModelRouteOptions(doc.config), [doc.config]);
  const broadcastAliases = useMemo(() => extractBroadcastAliasOptions(doc.config), [doc.config]);

  const computedPatch = useMemo<Record<string, unknown>>(() => {
    if (!activeSection) return {};
    const minimal = buildMinimalMergePatch(baseValue, currentValue);
    if (minimal !== undefined) {
      return { [activeSection]: minimal };
    }
    return baseValue !== undefined ? { [activeSection]: baseValue } : {};
  }, [activeSection, baseValue, currentValue]);

  const displayedRawJson =
    rawPatchText !== null ? rawPatchText : JSON.stringify(computedPatch, null, 2);

  const sectionProvenance = useMemo(() => {
    if (!activeSection) return [];
    const prefix = `/${activeSection}`;
    return Object.entries(doc.provenance)
      .filter(([ptr]) => ptr === prefix || ptr.startsWith(`${prefix}/`))
      .sort(([a], [b]) => a.localeCompare(b));
  }, [doc.provenance, activeSection]);

  const resolvePatchPayload = (): Record<string, unknown> => {
    if (rawJsonMode && rawPatchText !== null) {
      return JSON.parse(rawPatchText) as Record<string, unknown>;
    }
    return computedPatch;
  };

  const handleDryRun = async () => {
    setError(null);
    setPlan(null);
    try {
      const parsed = resolvePatchPayload();
      setPhase('Running dry-run schema & policy validation');
      const res = await onValidatePatch(parsed, meshScope || undefined);
      setPlan(res);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Invalid JSON patch');
    } finally {
      setPhase(null);
    }
  };

  const handleApply = async () => {
    setError(null);
    try {
      const parsed = resolvePatchPayload();
      setPhase('Applying validated patch');
      const ok = await onApplyPatch(
        parsed,
        `advanced inspector edit (${activeSection || 'patch'})`,
        meshScope || undefined,
      );
      if (ok !== false && activeSection) {
        setDraftValues((prev) => {
          const next = { ...prev };
          delete next[activeSection];
          return next;
        });
        setRawPatchText(null);
      }
      setPlan(null);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to apply patch');
    } finally {
      setPhase(null);
    }
  };

  const handleExport = async () => {
    setError(null);
    setPhase('Generating deterministic YAML export');
    try {
      const text = await onExportYAML();
      setYamlText(text);
      setShowYamlDrawer(true);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'YAML export failed');
    } finally {
      setPhase(null);
    }
  };

  const handleImport = async () => {
    setError(null);
    setPhase('Validating and importing YAML');
    try {
      await onImportYAML(yamlText);
      setShowYamlDrawer(false);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'YAML import failed');
    } finally {
      setPhase(null);
    }
  };

  const hasStructuredSchema = Boolean(
    activeSchema &&
      (activeSchema.properties ||
        activeSchema.additionalProperties ||
        activeSchema.type ||
        activeSchema.enum ||
        activeSchema['x-aura-widget']),
  );

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 18 }} data-testid="advanced-inspector-screen">
      <div className="card">
        <div className="card-header">
          <div>
            <h1 className="card-title">All Settings Inspector</h1>
            <p className="card-subtitle">
              Recursive schema-driven editor covering all {sections.length} configuration sections{' '}
              {schemaETag ? <code className="mono">ETag {schemaETag}</code> : null} with provenance locks and dry-run
              diffing.
            </p>
          </div>
          <div className="row-actions">
            <button type="button" className="btn btn-sm" onClick={() => void handleExport()}>
              <DownloadIcon size={15} />
              <span>Export YAML</span>
            </button>
            <button type="button" className="btn btn-sm" onClick={() => setShowYamlDrawer((v) => !v)}>
              <UploadIcon size={15} />
              <span>Import YAML</span>
            </button>
          </div>
        </div>

        {phase && <PhaseProgress label={phase} />}
        {error && (
          <div className="banner banner-danger" role="alert">
            <span>{error}</span>
          </div>
        )}

        {showYamlDrawer && (
          <div className="card card-compact" style={{ background: 'var(--bg-subtle)' }}>
            <div className="field">
              <label className="field-label" htmlFor="yaml-import-box">
                Deterministic YAML (vault:// refs only — zero raw secret values)
              </label>
              <textarea
                id="yaml-import-box"
                className="textarea mono"
                style={{ minHeight: 140 }}
                value={yamlText}
                onChange={(e) => setYamlText(e.target.value)}
                placeholder="Paste aura.yaml document to validate and import..."
              />
            </div>
            <div className="row-actions" style={{ justifyContent: 'flex-end' }}>
              <button type="button" className="btn btn-sm" onClick={() => setShowYamlDrawer(false)}>
                Close
              </button>
              <button
                type="button"
                className="btn btn-primary btn-sm"
                onClick={() => void handleImport()}
                disabled={!yamlText.trim()}
              >
                Validate &amp; Import YAML
              </button>
            </div>
          </div>
        )}

        <div className="field">
          <label className="field-label" htmlFor="schema-search">
            Filter Schema Sections ({filteredSections.length})
          </label>
          <input
            id="schema-search"
            className="input"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder="Search by section name or domain group (e.g. self_improvement, channels, knowledge)..."
          />
        </div>

        <div style={{ display: 'flex', flexWrap: 'wrap', gap: 6 }}>
          {filteredSections.map(([name, node]) => (
            <button
              key={name}
              type="button"
              className={`btn btn-sm ${name === activeSection ? 'btn-primary' : ''}`}
              onClick={() => {
                setSelectedSection(name);
                setRawPatchText(null);
                setPlan(null);
              }}
            >
              <span className="mono">{name}</span>
              <span className="badge" style={{ fontSize: 10.5 }}>
                T{node['x-aura-tier'] ?? 1}
              </span>
            </button>
          ))}
        </div>
      </div>

      {activeSection && (
        <div className="card">
          <div className="card-header">
            <div>
              <h2 className="card-title">
                {activeSchema?.['x-aura-label'] || humanizeFieldName(activeSection)}{' '}
                <code className="mono" style={{ fontSize: 13, fontWeight: 500 }}>
                  /{activeSection}
                </code>
              </h2>
              <p className="card-subtitle">
                Group: <code className="mono">{activeSchema?.['x-aura-group'] || 'general'}</code> · Reload:{' '}
                <code className="mono">{activeSchema?.['x-aura-reload'] || 'hot'}</code> · Biometric:{' '}
                <code className="mono">{activeSchema?.['x-aura-biometric'] || 'never'}</code>
              </p>
            </div>
            <div className="row-actions">
              <span
                className={`badge ${activeSchema?.['x-aura-mesh-scope'] === 'node_local' ? 'badge-node' : 'badge-global'}`}
              >
                {activeSchema?.['x-aura-mesh-scope'] === 'node_local' ? (
                  <ServerNodeIcon size={12} />
                ) : (
                  <GlobeIcon size={12} />
                )}
                {activeSchema?.['x-aura-mesh-scope'] || 'global'}
              </span>
              <button
                type="button"
                className={`btn btn-sm ${rawJsonMode ? 'btn-primary' : ''}`}
                onClick={() => {
                  setRawJsonMode((prev) => {
                    const next = !prev;
                    if (next) {
                      setRawPatchText(JSON.stringify(computedPatch, null, 2));
                    } else {
                      setRawPatchText(null);
                    }
                    return next;
                  });
                }}
                data-testid="toggle-raw-json-button"
              >
                <CodeIcon size={14} />
                <span>{rawJsonMode ? 'Hide Raw JSON' : 'View / Edit Raw JSON'}</span>
              </button>
            </div>
          </div>

          {isTier3 && (
            <div className="banner banner-warn" role="status" data-testid="tier3-readonly-banner">
              <span className="row-actions">
                <LockIcon size={15} />
                <span>
                  <strong>Tier 3 Bootstrap Setting</strong> — Read-only in Control Plane; edit host bootstrap config
                  directly on the server.
                </span>
              </span>
            </div>
          )}

          {sectionProvenance.length > 0 && (
            <div className="table-wrap">
              <table className="table">
                <thead>
                  <tr>
                    <th>JSON Pointer</th>
                    <th>Source</th>
                    <th>Lock Status</th>
                    <th>Mesh Scope</th>
                  </tr>
                </thead>
                <tbody>
                  {sectionProvenance.map(([ptr, prov]) => (
                    <tr key={ptr}>
                      <td className="mono">{ptr}</td>
                      <td className="mono">{prov.source}</td>
                      <td>
                        {prov.locked ? (
                          <span className="badge badge-danger">
                            <LockIcon size={12} />
                            {prov.source === 'env'
                              ? 'Locked by ENV'
                              : prov.source === 'yaml'
                                ? 'Locked by YAML'
                                : 'Tier 3 Bootstrap'}
                          </span>
                        ) : (
                          <span className="badge badge-success">Editable</span>
                        )}
                      </td>
                      <td>
                        <span className={`badge ${prov.mesh_scope === 'node_local' ? 'badge-node' : 'badge-global'}`}>
                          {prov.mesh_scope}
                        </span>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}

          {hasStructuredSchema && activeSchema ? (
            <SchemaFormRenderer
              schema={activeSchema}
              value={currentValue}
              pointerPrefix={`/${activeSection}`}
              provenance={doc.provenance}
              secrets={secrets}
              modelRoutes={modelRoutes}
              broadcastAliases={broadcastAliases}
              readOnly={isTier3}
              onChange={(nextVal) => {
                setDraftValues((prev) => ({ ...prev, [activeSection]: nextVal }));
                setRawPatchText(null);
                setPlan(null);
              }}
              onOpenSecretMigration={onOpenSecretMigration}
            />
          ) : (
            <div className="banner" role="status">
              <span>
                Structured schema fields for <code className="mono">/{activeSection}</code> are unavailable. Toggle{' '}
                <strong>View / Edit Raw JSON</strong> for direct patch inspection.
              </span>
            </div>
          )}

          {rawJsonMode && (
            <div className="field" data-testid="raw-json-editor-panel">
              <label className="field-label" htmlFor="inspector-patch-json">
                RFC 7396 Merge Patch JSON
              </label>
              <textarea
                id="inspector-patch-json"
                className="textarea mono"
                style={{ minHeight: 140 }}
                value={displayedRawJson}
                disabled={isTier3}
                onChange={(e) => setRawPatchText(e.target.value)}
              />
            </div>
          )}

          <div className="row-actions" style={{ justifyContent: 'space-between', flexWrap: 'wrap' }}>
            <select
              aria-label="Target Mesh Scope"
              className="select select-sm"
              style={{ width: 'auto', minWidth: 200 }}
              value={meshScope}
              disabled={isTier3}
              onChange={(e) => setMeshScope(e.target.value as '' | 'global' | 'node_local')}
            >
              <option value="">Auto-detect mesh_scope</option>
              <option value="global">Enforce global scope</option>
              <option value="node_local">Force node_local scope</option>
            </select>
            <div className="row-actions">
              <button
                type="button"
                className="btn btn-sm"
                onClick={() => void handleDryRun()}
                disabled={phase !== null || isTier3}
              >
                Dry-Run Diff Preview
              </button>
              <button
                type="button"
                className="btn btn-primary btn-sm"
                onClick={() => void handleApply()}
                disabled={phase !== null || isTier3}
              >
                Apply Patch
              </button>
            </div>
          </div>

          {plan && (
            <div className="diff-list" aria-label="Dry-run diff preview">
              <div className="row-actions">
                <span className={`badge ${plan.valid ? 'badge-success' : 'badge-danger'}`}>
                  {plan.valid ? 'Valid' : 'Validation Failed'}
                </span>
                <span className="badge">Tier {plan.tier_required}</span>
                {plan.biometric_required && <span className="badge badge-warn">Passkey Required</span>}
                {plan.restart_required && <span className="badge badge-warn">Restart Required</span>}
              </div>
              {plan.diff.map((d) => (
                <div key={d.path} className="diff-row">
                  <code className="mono" style={{ fontWeight: 600 }}>
                    {d.path}
                  </code>
                  <span className="mono" style={{ fontSize: 12 }}>
                    {JSON.stringify(d.before)} → {JSON.stringify(d.after)}
                  </span>
                </div>
              ))}
            </div>
          )}
        </div>
      )}
    </div>
  );
}
