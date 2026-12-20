import { useState } from 'react';
import type { SecretMeta } from '../../api/types';
import { FingerprintIcon, GlobeIcon, PlusIcon, ServerNodeIcon, TrashIcon } from '../../components/Icons';

interface SecretsScreenProps {
  secrets: SecretMeta[];
  onPutSecret: (name: string, value: string, meshScope: 'global' | 'node_local') => Promise<boolean | void>;
  onDeleteSecret: (name: string) => Promise<void>;
}

export function SecretsScreen({ secrets, onPutSecret, onDeleteSecret }: SecretsScreenProps) {
  const [name, setName] = useState('');
  const [value, setValue] = useState('');
  const [meshScope, setMeshScope] = useState<'global' | 'node_local'>('global');
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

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

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 18 }}>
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
    </div>
  );
}
