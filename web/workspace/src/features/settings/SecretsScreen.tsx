import { useMemo, useState } from 'react';
import type {
  LegacyFileSecretItem,
  LegacySecretsResponse,
  SecretMeta,
  SecretMigrateItemRequest,
  SecretMigrateResponse,
} from '../../api/types';
import {
  AlertTriangleIcon,
  CheckCircleIcon,
  CopyIcon,
  FingerprintIcon,
  GlobeIcon,
  LockIcon,
  PlusIcon,
  ServerNodeIcon,
  TrashIcon,
  XIcon,
} from '../../components/Icons';
import { PhaseProgress } from '../../components/PhaseProgress';

interface SecretsScreenProps {
  secrets: SecretMeta[];
  legacySecrets?: LegacySecretsResponse;
  onPutSecret: (name: string, value: string, meshScope: 'global' | 'node_local') => Promise<boolean | void>;
  onDeleteSecret: (name: string) => Promise<void>;
  onMigrateLegacySecrets?: (
    items: SecretMigrateItemRequest[],
    verifyConnectivity: boolean,
  ) => Promise<SecretMigrateResponse | null>;
  onRefreshLegacy?: () => Promise<void>;
}

const VALID_VAULT_NAME_RE = /^[a-z][a-z0-9_.-]{0,63}$/;

interface MigrationDraftItem {
  selected: boolean;
  targetVaultName: string;
  meshScope: 'global' | 'node_local';
}

export function SecretsScreen({
  secrets,
  legacySecrets,
  onPutSecret,
  onDeleteSecret,
  onMigrateLegacySecrets,
  onRefreshLegacy,
}: SecretsScreenProps) {
  const [name, setName] = useState('');
  const [value, setValue] = useState('');
  const [meshScope, setMeshScope] = useState<'global' | 'node_local'>('global');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const [migrationOpen, setMigrationOpen] = useState(false);
  const [migrationStep, setMigrationStep] = useState<1 | 2 | 3>(1);
  const [drafts, setDrafts] = useState<Record<string, MigrationDraftItem>>({});
  const [verifyConnectivity, setVerifyConnectivity] = useState(true);
  const [migrationBusy, setMigrationBusy] = useState(false);
  const [migrationError, setMigrationError] = useState<string | null>(null);
  const [migrationResult, setMigrationResult] = useState<SecretMigrateResponse | null>(null);
  const [copiedCmd, setCopiedCmd] = useState<string | null>(null);

  const legacyItems = legacySecrets?.items || [];
  const readyLegacyCount = useMemo(
    () => legacyItems.filter((item) => item.status === 'ready' && !item.locked).length,
    [legacyItems],
  );

  const openMigrationModal = () => {
    const initial: Record<string, MigrationDraftItem> = {};
    for (const item of legacyItems) {
      initial[item.source_id] = {
        selected: item.status === 'ready' && !item.locked,
        targetVaultName: item.suggested_vault_name || 'migrated_secret',
        meshScope: 'global',
      };
    }
    setDrafts(initial);
    setMigrationStep(1);
    setMigrationError(null);
    setMigrationResult(null);
    setVerifyConnectivity(true);
    setMigrationOpen(true);
  };

  const selectedItems = useMemo(() => {
    const out: Array<{ item: LegacyFileSecretItem; draft: MigrationDraftItem }> = [];
    for (const item of legacyItems) {
      const d = drafts[item.source_id];
      if (d?.selected && item.status === 'ready' && !item.locked) {
        out.push({ item, draft: d });
      }
    }
    return out;
  }, [legacyItems, drafts]);

  const invalidSelectionError = useMemo(() => {
    if (selectedItems.length === 0) return 'Select at least one ready file:// secret to migrate.';
    const seen = new Set<string>();
    for (const { draft } of selectedItems) {
      const clean = draft.targetVaultName.trim();
      if (!VALID_VAULT_NAME_RE.test(clean)) {
        return `Invalid vault name "${clean}". Use lowercase letters, digits, _, ., or - starting with a-z.`;
      }
      if (seen.has(clean)) {
        return `Duplicate target vault name "${clean}" in migration batch.`;
      }
      seen.add(clean);
    }
    return null;
  }, [selectedItems]);

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!name.trim() || !value.trim() || busy) return;
    setError(null);
    setBusy(true);
    try {
      const committed = await onPutSecret(name.trim(), value, meshScope);
      if (committed !== false) {
        setName('');
        setValue('');
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to store secret');
    } finally {
      setBusy(false);
    }
  };

  const handleDelete = async (secretName: string) => {
    setError(null);
    try {
      await onDeleteSecret(secretName);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to delete secret');
    }
  };

  const handleExecuteMigration = async () => {
    if (!onMigrateLegacySecrets || invalidSelectionError) return;
    setMigrationError(null);
    setMigrationBusy(true);
    try {
      const reqItems: SecretMigrateItemRequest[] = selectedItems.map(({ item, draft }) => ({
        source_id: item.source_id,
        target_vault_name: draft.targetVaultName.trim(),
        mesh_scope: draft.meshScope,
        expected_content_sha256: item.content_sha256 || '',
      }));
      const res = await onMigrateLegacySecrets(reqItems, verifyConnectivity);
      if (res) {
        setMigrationResult(res);
        setMigrationStep(3);
      }
    } catch (err) {
      setMigrationError(err instanceof Error ? err.message : 'Legacy secret migration failed');
    } finally {
      setMigrationBusy(false);
    }
  };

  const copyCommand = async (cmd: string) => {
    try {
      await navigator.clipboard?.writeText(cmd);
      setCopiedCmd(cmd);
      setTimeout(() => setCopiedCmd((prev) => (prev === cmd ? null : prev)), 2000);
    } catch {
      return;
    }
  };

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 18 }} data-testid="secrets-screen">
      {legacyItems.length > 0 && (
        <div className="card" style={{ borderColor: 'var(--warn-border)' }} data-testid="legacy-secrets-banner">
          <div className="card-header">
            <div className="row-actions">
              <AlertTriangleIcon size={18} />
              <div>
                <h2 className="card-title">
                  Legacy <code className="mono">file://</code> Secrets Detected ({legacyItems.length})
                </h2>
                <p className="card-subtitle">
                  Control Plane enforces encrypted <code className="mono">vault://</code> credentials. Migrate{' '}
                  {readyLegacyCount} ready host secret file(s) atomically with Passkey verification and live
                  connectivity checks.
                </p>
              </div>
            </div>
            <div className="row-actions">
              {onRefreshLegacy && (
                <button type="button" className="btn btn-sm" onClick={() => void onRefreshLegacy()}>
                  Rescan
                </button>
              )}
              <button
                type="button"
                className="btn btn-primary btn-sm"
                onClick={openMigrationModal}
                data-testid="open-legacy-migration-button"
              >
                <FingerprintIcon size={14} />
                <span>Migrate to Vault</span>
              </button>
            </div>
          </div>
          <div className="row-actions" style={{ flexWrap: 'wrap', gap: 6 }}>
            {legacyItems.map((item) => (
              <span key={item.source_id} className="badge badge-warn mono">
                {item.basename} ({item.config_paths.length} ref{item.config_paths.length === 1 ? '' : 's'}) ·{' '}
                {item.status}
              </span>
            ))}
          </div>
        </div>
      )}

      <div className="card">
        <div className="card-header">
          <div>
            <h1 className="card-title">Secrets Vault</h1>
            <p className="card-subtitle">
              Write-only AES-256-GCM envelope store (<code className="mono">vault://</code>). Plaintext values are
              never returned after write.
            </p>
          </div>
          <span className="badge badge-warn">
            <FingerprintIcon size={12} /> Passkey Required for Every Write / Delete
          </span>
        </div>

        {error && (
          <div className="banner banner-danger" role="alert">
            <span>{error}</span>
          </div>
        )}

        <form onSubmit={(e) => void handleSubmit(e)} className="grid-2" style={{ alignItems: 'end' }}>
          <div className="field">
            <label className="field-label" htmlFor="secret-name">
              Secret Name
            </label>
            <input
              id="secret-name"
              className="input mono"
              value={name}
              onChange={(e) => setName(e.target.value)}
              placeholder="anthropic_api_key"
              autoComplete="off"
            />
          </div>
          <div className="field">
            <label className="field-label" htmlFor="secret-scope">
              Mesh Scope
            </label>
            <select
              id="secret-scope"
              className="select"
              value={meshScope}
              onChange={(e) => setMeshScope(e.target.value as 'global' | 'node_local')}
            >
              <option value="global">Global (Replicable via Mesh KEK)</option>
              <option value="node_local">Node Local (Host-only)</option>
            </select>
          </div>
          <div className="field">
            <label className="field-label" htmlFor="secret-value">
              Secret Value (Write-Only)
            </label>
            <input
              id="secret-value"
              type="password"
              className="input mono"
              value={value}
              onChange={(e) => setValue(e.target.value)}
              placeholder="Paste secret value"
              autoComplete="off"
            />
          </div>
          <div className="row-actions">
            <button type="submit" className="btn btn-primary" disabled={!name.trim() || !value.trim() || busy}>
              <PlusIcon size={16} />
              <span>Add / Rotate Secret</span>
            </button>
          </div>
        </form>
      </div>

      <div className="card">
        <h2 className="card-title">Configured Vault Secrets ({secrets.length})</h2>
        {secrets.length === 0 ? (
          <p className="card-subtitle">No vault secrets stored yet.</p>
        ) : (
          <div className="table-wrap">
            <table className="table">
              <thead>
                <tr>
                  <th>Reference</th>
                  <th>Fingerprint</th>
                  <th>Scope</th>
                  <th>Key Version</th>
                  <th>Updated</th>
                  <th />
                </tr>
              </thead>
              <tbody>
                {secrets.map((s) => (
                  <tr key={s.name}>
                    <td className="mono" style={{ fontWeight: 600 }}>
                      vault://{s.name}
                    </td>
                    <td className="mono">{s.fingerprint}</td>
                    <td>
                      <span className={`badge ${s.mesh_scope === 'node_local' ? 'badge-node' : 'badge-global'}`}>
                        {s.mesh_scope === 'node_local' ? <ServerNodeIcon size={12} /> : <GlobeIcon size={12} />}
                        {s.mesh_scope}
                      </span>
                    </td>
                    <td className="mono">v{s.key_version}</td>
                    <td className="mono">{s.updated_at ? s.updated_at.slice(0, 19).replace('T', ' ') : '—'}</td>
                    <td style={{ textAlign: 'right' }}>
                      <button
                        type="button"
                        className="btn btn-ghost btn-icon"
                        aria-label={`Delete secret ${s.name}`}
                        onClick={() => void handleDelete(s.name)}
                      >
                        <TrashIcon size={15} />
                      </button>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        )}
      </div>

      {migrationOpen && (
        <div
          className="modal-backdrop"
          role="dialog"
          aria-modal="true"
          aria-labelledby="legacy-migration-modal-title"
          data-testid="legacy-migration-modal"
        >
          <div className="modal-panel" style={{ maxWidth: 680 }}>
            <div className="card-header">
              <div>
                <h2 id="legacy-migration-modal-title" className="card-title">
                  Guided Legacy Secret Migration
                </h2>
                <p className="card-subtitle">
                  Atomically encrypt host <code className="mono">file://</code> secrets into{' '}
                  <code className="mono">vault://</code> and rewrite referencing config paths.
                </p>
              </div>
              <button
                type="button"
                className="btn btn-ghost btn-icon"
                aria-label="Close migration modal"
                onClick={() => setMigrationOpen(false)}
              >
                <XIcon size={16} />
              </button>
            </div>

            <div className="stepper" aria-label="Migration steps">
              <div className={`step-pill ${migrationStep === 1 ? 'active' : migrationStep > 1 ? 'done' : ''}`}>
                1. Review Files
              </div>
              <div className={`step-pill ${migrationStep === 2 ? 'active' : migrationStep > 2 ? 'done' : ''}`}>
                2. Passkey Sign
              </div>
              <div className={`step-pill ${migrationStep === 3 ? 'active' : ''}`}>3. Verify &amp; Shred</div>
            </div>

            {migrationBusy && (
              <PhaseProgress label="Verifying Passkey → Encrypting into Vault → Rewriting Config → Testing Connectivity" />
            )}

            {migrationError && (
              <div className="banner banner-danger" role="alert">
                <span>{migrationError}</span>
              </div>
            )}

            {migrationStep === 1 && (
              <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }} data-testid="migration-step-1">
                {legacyItems.map((item) => {
                  const d = drafts[item.source_id] || {
                    selected: false,
                    targetVaultName: item.suggested_vault_name,
                    meshScope: 'global' as const,
                  };
                  const canMigrate = item.status === 'ready' && !item.locked;
                  return (
                    <div key={item.source_id} className="card card-compact" style={{ background: 'var(--bg-subtle)' }}>
                      <div className="row-actions" style={{ justifyContent: 'space-between', flexWrap: 'wrap' }}>
                        <label className="row-actions" style={{ cursor: canMigrate ? 'pointer' : 'not-allowed' }}>
                          <input
                            type="checkbox"
                            checked={d.selected && canMigrate}
                            disabled={!canMigrate}
                            onChange={(e) =>
                              setDrafts((prev) => ({
                                ...prev,
                                [item.source_id]: { ...d, selected: e.target.checked },
                              }))
                            }
                          />
                          <strong className="mono">{item.display_path}</strong>
                        </label>
                        <div className="row-actions">
                          {item.file_fingerprint && <span className="badge mono">{item.file_fingerprint}</span>}
                          <span
                            className={`badge ${
                              canMigrate ? 'badge-success' : item.locked ? 'badge-warn' : 'badge-danger'
                            }`}
                          >
                            {item.locked && <LockIcon size={11} />}
                            {item.status}
                          </span>
                        </div>
                      </div>
                      <div className="field-hint mono" style={{ fontSize: 11.5 }}>
                        Paths: {item.config_paths.join(', ')} · Layer: {item.source_layer}
                      </div>
                      {canMigrate && (
                        <div className="grid-2">
                          <div className="field">
                            <label className="field-label" htmlFor={`mig-name-${item.source_id}`}>
                              Target Vault Name
                            </label>
                            <input
                              id={`mig-name-${item.source_id}`}
                              className="input input-sm mono"
                              value={d.targetVaultName}
                              onChange={(e) =>
                                setDrafts((prev) => ({
                                  ...prev,
                                  [item.source_id]: { ...d, targetVaultName: e.target.value },
                                }))
                              }
                            />
                          </div>
                          <div className="field">
                            <label className="field-label" htmlFor={`mig-scope-${item.source_id}`}>
                              Mesh Scope
                            </label>
                            <select
                              id={`mig-scope-${item.source_id}`}
                              className="select select-sm"
                              value={d.meshScope}
                              onChange={(e) =>
                                setDrafts((prev) => ({
                                  ...prev,
                                  [item.source_id]: {
                                    ...d,
                                    meshScope: e.target.value as 'global' | 'node_local',
                                  },
                                }))
                              }
                            >
                              <option value="global">Global</option>
                              <option value="node_local">Node Local</option>
                            </select>
                          </div>
                        </div>
                      )}
                    </div>
                  );
                })}

                <label className="row-actions" style={{ cursor: 'pointer' }}>
                  <input
                    type="checkbox"
                    checked={verifyConnectivity}
                    onChange={(e) => setVerifyConnectivity(e.target.checked)}
                  />
                  <span>Run live connectivity verification probes after migration</span>
                </label>

                {invalidSelectionError && <div className="field-hint">{invalidSelectionError}</div>}

                <div className="row-actions" style={{ justifyContent: 'flex-end' }}>
                  <button type="button" className="btn btn-sm" onClick={() => setMigrationOpen(false)}>
                    Cancel
                  </button>
                  <button
                    type="button"
                    className="btn btn-primary btn-sm"
                    disabled={Boolean(invalidSelectionError)}
                    onClick={() => {
                      setMigrationError(null);
                      setMigrationStep(2);
                    }}
                  >
                    Continue to Passkey Sign ({selectedItems.length})
                  </button>
                </div>
              </div>
            )}

            {migrationStep === 2 && (
              <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }} data-testid="migration-step-2">
                <p className="card-subtitle">
                  Verify with your hardware Passkey to bind the content SHA-256 fingerprints below under{' '}
                  <code className="mono">aura-config-apply-v1</code>. Plaintext bytes stay strictly inside Station.
                </p>
                <div className="diff-list">
                  {selectedItems.map(({ item, draft }) => (
                    <div key={item.source_id} className="diff-row">
                      <code className="mono" style={{ fontWeight: 600 }}>
                        {item.display_path} → vault://{draft.targetVaultName.trim()} ({draft.meshScope})
                      </code>
                      <span className="mono" style={{ fontSize: 11.5 }}>
                        {item.file_fingerprint || 'sha256 verified'} · {item.config_paths.join(', ')}
                      </span>
                    </div>
                  ))}
                </div>
                <div className="row-actions" style={{ justifyContent: 'space-between' }}>
                  <button
                    type="button"
                    className="btn btn-sm"
                    disabled={migrationBusy}
                    onClick={() => setMigrationStep(1)}
                  >
                    Back
                  </button>
                  <button
                    type="button"
                    className="btn btn-primary"
                    disabled={migrationBusy}
                    onClick={() => void handleExecuteMigration()}
                    data-testid="confirm-legacy-migration-button"
                  >
                    <FingerprintIcon size={16} />
                    <span>Sign with Passkey &amp; Migrate</span>
                  </button>
                </div>
              </div>
            )}

            {migrationStep === 3 && migrationResult && (
              <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }} data-testid="migration-step-3">
                <div className="banner banner-success">
                  <span className="row-actions">
                    <CheckCircleIcon size={16} />
                    <span>
                      Committed revision #{migrationResult.revision} · Reloaded:{' '}
                      {(migrationResult.reloaded_subsystems || []).join(', ') || 'config'}
                    </span>
                  </span>
                </div>

                {migrationResult.migrated.map((item) => (
                  <div key={item.source_id} className="card card-compact" style={{ background: 'var(--bg-subtle)' }}>
                    <div className="row-actions" style={{ justifyContent: 'space-between', flexWrap: 'wrap' }}>
                      <strong className="mono">vault://{item.target_vault_name}</strong>
                      <div className="row-actions">
                        <span className="badge mono">{item.fingerprint}</span>
                        {item.connectivity?.tested && (
                          <span className={`badge ${item.connectivity.ok ? 'badge-success' : 'badge-danger'}`}>
                            {item.connectivity.ok
                              ? `Verified · HTTP ${item.connectivity.status || 200} · ${item.connectivity.latency_ms || 0}ms`
                              : item.connectivity.message || 'Connectivity check failed'}
                          </span>
                        )}
                      </div>
                    </div>
                    <div className="field-hint mono" style={{ fontSize: 11.5 }}>
                      Updated paths: {item.config_paths.join(', ')}
                    </div>
                    <div
                      className="card card-compact"
                      style={{ marginTop: 6, background: 'var(--bg-surface)' }}
                      data-testid={`shred-guidance-${item.target_vault_name}`}
                    >
                      <span className="field-label">Safe Host Shred Guidance ({item.shred_guidance.display_path})</span>
                      {item.shred_guidance.yaml_cleanup_required && (
                        <div className="field-hint" style={{ color: 'var(--warn-ink)' }}>
                          Remove remaining <code className="mono">file://</code> references from{' '}
                          <code className="mono">aura.yaml</code> before shredding.
                        </div>
                      )}
                      <div className="row-actions" style={{ justifyContent: 'space-between', gap: 6 }}>
                        <code className="mono" style={{ fontSize: 11.5, wordBreak: 'break-all' }}>
                          {item.shred_guidance.cli_cmd}
                        </code>
                        <button
                          type="button"
                          className="btn btn-ghost btn-sm"
                          onClick={() => void copyCommand(item.shred_guidance.cli_cmd)}
                        >
                          <CopyIcon size={12} />
                          <span>{copiedCmd === item.shred_guidance.cli_cmd ? 'Copied' : 'Copy CLI'}</span>
                        </button>
                      </div>
                      {item.shred_guidance.linux_cmd && (
                        <code className="mono field-hint" style={{ fontSize: 11 }}>
                          Linux: {item.shred_guidance.linux_cmd}
                        </code>
                      )}
                      {item.shred_guidance.macos_cmd && (
                        <code className="mono field-hint" style={{ fontSize: 11 }}>
                          macOS: {item.shred_guidance.macos_cmd}
                        </code>
                      )}
                    </div>
                  </div>
                ))}

                <div className="row-actions" style={{ justifyContent: 'flex-end' }}>
                  <button type="button" className="btn btn-primary btn-sm" onClick={() => setMigrationOpen(false)}>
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
