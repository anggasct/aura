import type { WorkspaceDiffFile } from '../api/types';

interface DiffViewerProps {
  diff: string;
  files?: WorkspaceDiffFile[];
  truncated?: boolean;
  redacted?: boolean;
}

export function DiffViewer({ diff, files, truncated, redacted }: DiffViewerProps) {
  const lines = diff ? diff.split('\n') : [];

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
      {(truncated || redacted || (files && files.length > 0)) && (
        <div className="row-actions">
          {files &&
            files.map((f) => (
              <span key={f.path} className="badge mono">
                {f.path} (+{f.additions} / -{f.deletions})
              </span>
            ))}
          {redacted && <span className="badge badge-accent">Vault Redacted</span>}
          {truncated && <span className="badge badge-warn">Truncated to 512 KiB</span>}
        </div>
      )}

      {lines.length === 0 ? (
        <p className="card-subtitle">No diff changes to display.</p>
      ) : (
        <div className="diff-view" role="region" aria-label="Unified diff viewer">
          {lines.map((line, idx) => {
            let cls = 'diff-line';
            if (line.startsWith('+++') || line.startsWith('---') || line.startsWith('@@')) {
              cls += ' hunk';
            } else if (line.startsWith('+')) {
              cls += ' add';
            } else if (line.startsWith('-')) {
              cls += ' del';
            }
            return (
              <div key={idx} className={cls}>
                {line || ' '}
              </div>
            );
          })}
        </div>
      )}
    </div>
  );
}
