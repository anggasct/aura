import type { ConfigRevision } from '../api/types';
import { FingerprintIcon, GlobeIcon, HistoryIcon, ServerNodeIcon } from '../components/Icons';

interface RevisionsScreenProps {
  activeRevision: number;
  revisions: ConfigRevision[];
  onRollback: (targetRevision: number) => Promise<void>;
}

export function RevisionsScreen({ activeRevision, revisions, onRollback }: RevisionsScreenProps) {
  return (
    <div className="card">
      <div className="card-header">
        <div>
          <h1 className="card-title">Revision History &amp; Rollback</h1>
          <p className="card-subtitle">
            Append-only audit trail. Rolling back creates a forward revision preserving full cryptographic history.
          </p>
        </div>
        <span className="badge badge-accent mono">Active Revision #{activeRevision}</span>
      </div>

      {revisions.length === 0 ? (
        <p className="card-subtitle">No configuration revisions committed yet.</p>
      ) : (
        <div className="table-wrap">
          <table className="table">
            <thead>
              <tr>
                <th>Rev</th>
                <th>Scope &amp; Signature</th>
                <th>Tier</th>
                <th>Reason</th>
                <th>HLC / Timestamp</th>
                <th />
              </tr>
            </thead>
            <tbody>
              {revisions.map((rev) => (
                <tr key={rev.revision}>
                  <td className="mono" style={{ fontWeight: 700 }}>
                    #{rev.revision}
                    {rev.revision === activeRevision && (
                      <span className="badge badge-success" style={{ marginLeft: 8 }}>
                        Active
                      </span>
                    )}
                  </td>
                  <td>
                    <div className="row-actions">
                      <span className={`badge ${rev.mesh_scope === 'node_local' ? 'badge-node' : 'badge-global'}`}>
                        {rev.mesh_scope === 'node_local' ? <ServerNodeIcon size={12} /> : <GlobeIcon size={12} />}
                        {rev.mesh_scope}
                      </span>
                      {rev.owner_sig_alg && <span className="badge mono">{rev.owner_sig_alg}</span>}
                      {rev.biometric_verified && (
                        <span className="badge badge-success">
                          <FingerprintIcon size={12} /> Verified
                        </span>
                      )}
                    </div>
                  </td>
                  <td className="mono">Tier {rev.tier_applied}</td>
                  <td>
                    {rev.reason || '—'}
                    {rev.rollback_from_revision > 0 && (
                      <span className="badge mono" style={{ marginLeft: 8 }}>
                        from #{rev.rollback_from_revision}
                      </span>
                    )}
                  </td>
                  <td className="mono" style={{ fontSize: 12 }}>
                    {rev.hlc_ts || rev.created_at.slice(0, 19).replace('T', ' ')}
                  </td>
                  <td style={{ textAlign: 'right' }}>
                    {rev.revision !== activeRevision && (
                      <button
                        type="button"
                        className="btn"
                        style={{ minHeight: 40, padding: '0 12px', fontSize: 13 }}
                        onClick={() => onRollback(rev.revision)}
                      >
                        <HistoryIcon size={14} />
                        <span>Rollback to #{rev.revision}</span>
                      </button>
                    )}
                  </td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </div>
  );
}
