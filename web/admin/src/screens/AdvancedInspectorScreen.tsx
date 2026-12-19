import { useMemo, useState } from 'react';
import type { ConfigDocumentResponse, JsonSchemaNode, PatchPlan } from '../api/types';
import { DownloadIcon, GlobeIcon, LockIcon, ServerNodeIcon, UploadIcon } from '../components/Icons';
import { PhaseProgress } from '../components/PhaseProgress';

interface AdvancedInspectorScreenProps {
  doc: ConfigDocumentResponse;
  schema: JsonSchemaNode | null;
  schemaETag: string | null;
  onValidatePatch: (patch: Record<string, unknown>, meshScope?: 'global' | 'node_local') => Promise<PatchPlan>;
  onApplyPatch: (patch: Record<string, unknown>, reason: string, meshScope?: 'global' | 'node_local') => Promise<void>;
  onExportYAML: () => Promise<string>;
  onImportYAML: (yaml: string) => Promise<void>;
}

export function AdvancedInspectorScreen({
  doc,
  schema,
  schemaETag,
  onValidatePatch,
  onApplyPatch,
  onExportYAML,
  onImportYAML,
}: AdvancedInspectorScreenProps) {
  const sections = useMemo(() => {
    const props = schema?.properties || {};
    return Object.entries(props).sort(([a], [b]) => a.localeCompare(b));
  }, [schema]);

  const [query, setQuery] = useState('');
  const [selectedSection, setSelectedSection] = useState<string>('');
  const [patchText, setPatchText] = useState('{}');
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
          .includes(q),
    );
  }, [sections, query]);

  const activeSection = selectedSection || (filteredSections[0]?.[0] ?? '');
  const activeSchema = activeSection ? schema?.properties?.[activeSection] : undefined;
  const activeValue = activeSection ? doc.config[activeSection] : undefined;

  const sectionProvenance = useMemo(() => {
    if (!activeSection) return [];
    const prefix = `/${activeSection}`;
    return Object.entries(doc.provenance)
      .filter(([ptr]) => ptr === prefix || ptr.startsWith(`${prefix}/`))
      .sort(([a], [b]) => a.localeCompare(b));
  }, [doc.provenance, activeSection]);

  const handleDryRun = async () => {
    setError(null);
    setPlan(null);
    try {
      const parsed = JSON.parse(patchText) as Record<string, unknown>;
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
      const parsed = JSON.parse(patchText) as Record<string, unknown>;
      setPhase('Applying validated patch');
      await onApplyPatch(parsed, `advanced inspector edit (${activeSection || 'patch'})`, meshScope || undefined);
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

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 20 }}>
      <div className="card">
        <div className="card-header">
          <div>
            <h1 className="card-title">Advanced Settings Inspector</h1>
            <p className="card-subtitle">
              Schema-driven view of all {sections.length} configuration sections{' '}
              {schemaETag ? <code className="mono">ETag {schemaETag}</code> : null} with provenance locks and dry-run
              diffing.
            </p>
          </div>
          <div className="row-actions">
            <button type="button" className="btn" onClick={handleExport}>
              <DownloadIcon size={16} />
              <span>Export YAML</span>
            </button>
            <button type="button" className="btn" onClick={() => setShowYamlDrawer((v) => !v)}>
              <UploadIcon size={16} />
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
          <div className="card" style={{ background: 'var(--bg-subtle)' }}>
            <div className="field">
              <label className="field-label" htmlFor="yaml-import-box">
                Deterministic YAML (vault:// refs only — zero raw secret values)
              </label>
              <textarea
                id="yaml-import-box"
                className="textarea mono"
                style={{ minHeight: 160 }}
                value={yamlText}
                onChange={(e) => setYamlText(e.target.value)}
                placeholder="Paste aura.yaml document to validate and import..."
              />
            </div>
            <div className="row-actions" style={{ justifyContent: 'flex-end' }}>
              <button type="button" className="btn" onClick={() => setShowYamlDrawer(false)}>
                Close
              </button>
              <button type="button" className="btn btn-primary" onClick={handleImport} disabled={!yamlText.trim()}>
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
            placeholder="Search by section name or x-aura-group (e.g. models, security, storage)..."
          />
        </div>

        <div style={{ display: 'flex', flexWrap: 'wrap', gap: 8 }}>
          {filteredSections.map(([name, node]) => (
            <button
              key={name}
              type="button"
              className={`btn ${name === activeSection ? 'btn-primary' : ''}`}
              style={{ minHeight: 40, padding: '0 12px', fontSize: 13 }}
              onClick={() => {
                setSelectedSection(name);
                setPatchText(JSON.stringify({ [name]: doc.config[name] ?? {} }, null, 2));
                setPlan(null);
              }}
            >
              <span className="mono">{name}</span>
              <span className="badge" style={{ fontSize: 11 }}>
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
              <h2 className="card-title mono">/{activeSection}</h2>
              <p className="card-subtitle">
                Group: <code className="mono">{activeSchema?.['x-aura-group'] || 'advanced'}</code> · Reload:{' '}
                <code className="mono">{activeSchema?.['x-aura-reload'] || 'hot'}</code> · Biometric:{' '}
                <code className="mono">{activeSchema?.['x-aura-biometric'] || 'never'}</code>
              </p>
            </div>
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
          </div>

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
                        <div className="row-actions">
                          <span className={`badge ${prov.mesh_scope === 'node_local' ? 'badge-node' : 'badge-global'}`}>
                            {prov.mesh_scope}
                          </span>
                          {prov.node_override && <span className="badge badge-node">Node Override</span>}
                        </div>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}

          <div className="field">
            <label className="field-label" htmlFor="inspector-patch-json">
              RFC 7396 Merge Patch JSON
            </label>
            <textarea
              id="inspector-patch-json"
              className="textarea mono"
              style={{ minHeight: 140 }}
              value={patchText === '{}' && activeValue !== undefined ? JSON.stringify({ [activeSection]: activeValue }, null, 2) : patchText}
              onChange={(e) => setPatchText(e.target.value)}
            />
          </div>

          <div className="row-actions" style={{ justifyContent: 'space-between' }}>
            <select
              aria-label="Target Mesh Scope"
              className="select"
              style={{ width: 'auto', minWidth: 220 }}
              value={meshScope}
              onChange={(e) => setMeshScope(e.target.value as '' | 'global' | 'node_local')}
            >
              <option value="">Auto-detect mesh_scope</option>
              <option value="global">Enforce global scope</option>
              <option value="node_local">Force node_local scope</option>
            </select>
            <div className="row-actions">
              <button type="button" className="btn" onClick={handleDryRun} disabled={phase !== null}>
                Dry-Run Diff Preview
              </button>
              <button type="button" className="btn btn-primary" onClick={handleApply} disabled={phase !== null}>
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
                <code className="mono" style={{ fontSize: 12 }}>
                  sha256:{plan.canonical_patch_sha256.slice(0, 12)}
                </code>
              </div>
              {(plan.errors || []).map((fe) => (
                <div key={`${fe.path}-${fe.message}`} className="banner banner-danger">
                  <span className="mono">
                    {fe.path}: {fe.message}
                  </span>
                </div>
              ))}
              {plan.diff.map((d) => (
                <div key={d.path} className="diff-row">
                  <code className="mono" style={{ fontWeight: 600 }}>
                    {d.path}
                  </code>
                  <span className="mono" style={{ fontSize: 12.5 }}>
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
