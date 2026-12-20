import { useCallback, useEffect, useState } from 'react';
import type { AuraWorkspaceClient } from '../../api/client';
import type {
  OperationPreviewResponse,
  WorkspaceCheckpoint,
  WorkspaceDiffResponse,
  WorkspaceFileResponse,
  WorkspaceTreeResponse,
} from '../../api/types';
import { DiffViewer } from '../../components/DiffViewer';
import {
  FileCodeIcon,
  FolderIcon,
  GitBranchIcon,
  HistoryIcon,
  RefreshIcon,
  TerminalIcon,
} from '../../components/Icons';
import { PhaseProgress } from '../../components/PhaseProgress';
import type { ChatTimelineItem } from '../chat/ChatWorkspace';

export type WorkbenchTab = 'files' | 'diff' | 'checkpoints' | 'logs';

interface CodingWorkbenchProps {
  client: AuraWorkspaceClient;
  sessionId: string;
  initialTab?: WorkbenchTab;
  initialWorktreeBranch?: string;
  toolLogs: ChatTimelineItem[];
  onConfirmRewind: (checkpoint: WorkspaceCheckpoint, preview: OperationPreviewResponse) => Promise<void>;
}

export function CodingWorkbench({
  client,
  sessionId,
  initialTab = 'files',
  initialWorktreeBranch = '',
  toolLogs,
  onConfirmRewind,
}: CodingWorkbenchProps) {
  const [tab, setTab] = useState<WorkbenchTab>(initialTab);
  const [currentPath, setCurrentPath] = useState('');
  const [tree, setTree] = useState<WorkspaceTreeResponse | null>(null);
  const [selectedFile, setSelectedFile] = useState<WorkspaceFileResponse | null>(null);
  const [diff, setDiff] = useState<WorkspaceDiffResponse | null>(null);
  const [diffWorktree, setDiffWorktree] = useState(initialWorktreeBranch);
  const [checkpoints, setCheckpoints] = useState<WorkspaceCheckpoint[]>([]);
  const [rewindPreview, setRewindPreview] = useState<{
    checkpoint: WorkspaceCheckpoint;
    preview: OperationPreviewResponse;
  } | null>(null);
  const [phase, setPhase] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    setTab(initialTab);
  }, [initialTab]);

  useEffect(() => {
    if (initialWorktreeBranch) {
      setDiffWorktree(initialWorktreeBranch);
      setTab('diff');
    }
  }, [initialWorktreeBranch]);

  const loadTree = useCallback(
    async (path: string) => {
      setError(null);
      setPhase('Loading workspace tree');
      try {
        const res = await client.getWorkspaceTree(path, 3);
        setTree(res);
        setCurrentPath(path);
      } catch (err) {
        setError(err instanceof Error ? err.message : 'Failed to list workspace files');
      } finally {
        setPhase(null);
      }
    },
    [client],
  );

  const loadFile = async (path: string) => {
    setError(null);
    setPhase(`Reading ${path}`);
    try {
      const res = await client.getWorkspaceFile(path);
      setSelectedFile(res);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Unable to inspect file');
    } finally {
      setPhase(null);
    }
  };

  const loadDiff = useCallback(
    async (opts?: { checkpointId?: string; worktree?: string }) => {
      setError(null);
      setPhase('Loading unified workspace diff');
      try {
        const res = await client.getWorkspaceDiff(opts);
        setDiff(res);
      } catch (err) {
        setError(err instanceof Error ? err.message : 'Failed to load workspace diff');
      } finally {
        setPhase(null);
      }
    },
    [client],
  );

  const loadCheckpoints = useCallback(async () => {
    if (!sessionId) return;
    setError(null);
    setPhase('Loading session checkpoints');
    try {
      const list = await client.listWorkspaceCheckpoints(sessionId);
      setCheckpoints(list);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to load checkpoints');
    } finally {
      setPhase(null);
    }
  }, [client, sessionId]);

  useEffect(() => {
    if (tab === 'files' && !tree) {
      void loadTree('');
    } else if (tab === 'diff') {
      void loadDiff(diffWorktree ? { worktree: diffWorktree } : undefined);
    } else if (tab === 'checkpoints') {
      void loadCheckpoints();
    }
  }, [tab, tree, diffWorktree, loadTree, loadDiff, loadCheckpoints]);

  const handlePreviewRewind = async (cp: WorkspaceCheckpoint) => {
    setError(null);
    setPhase(`Previewing /rewind to ${cp.id}`);
    try {
      const preview = await client.previewOperation('sessions.rewind', { target: cp.id, dry_run: true }, sessionId);
      setRewindPreview({ checkpoint: cp, preview });
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to preview rewind');
    } finally {
      setPhase(null);
    }
  };

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 12 }} data-testid="coding-workbench">
      <div className="row-actions" style={{ justifyContent: 'space-between' }}>
        <div className="segmented" role="tablist" aria-label="Coding Workbench views">
          {(
            [
              { id: 'files', label: 'Files' },
              { id: 'diff', label: 'Diff' },
              { id: 'checkpoints', label: '/rewind' },
              { id: 'logs', label: 'Tool Logs' },
            ] as const
          ).map((item) => (
            <button
              key={item.id}
              type="button"
              role="tab"
              aria-selected={tab === item.id}
              aria-pressed={tab === item.id}
              className="segmented-btn"
              onClick={() => setTab(item.id)}
            >
              {item.label}
            </button>
          ))}
        </div>
        <span className="badge mono">Read-Only Jail</span>
      </div>

      {phase && <PhaseProgress label={phase} />}
      {error && (
        <div className="banner banner-danger" role="alert">
          <span>{error}</span>
        </div>
      )}

      {tab === 'files' && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
          <div className="row-actions" style={{ justifyContent: 'space-between' }}>
            <span className="mono field-hint">
              {tree?.root_label || 'workspace'}/{currentPath}
            </span>
            <div className="row-actions">
              {currentPath && (
                <button
                  type="button"
                  className="btn btn-sm"
                  onClick={() => {
                    const parent = currentPath.split('/').slice(0, -1).join('/');
                    void loadTree(parent);
                  }}
                >
                  Up
                </button>
              )}
              <button type="button" className="btn btn-ghost btn-icon" aria-label="Refresh files" onClick={() => void loadTree(currentPath)}>
                <RefreshIcon size={14} />
              </button>
            </div>
          </div>

          <div style={{ display: 'flex', flexDirection: 'column', gap: 2 }}>
            {(tree?.entries || []).map((entry) => (
              <button
                key={entry.path}
                type="button"
                className={`tree-row ${selectedFile?.path === entry.path ? 'selected' : ''}`}
                onClick={() => {
                  if (entry.kind === 'dir') {
                    void loadTree(entry.path);
                  } else {
                    void loadFile(entry.path);
                  }
                }}
              >
                {entry.kind === 'dir' ? <FolderIcon size={15} /> : <FileCodeIcon size={15} />}
                <span className="mono">{entry.name}</span>
              </button>
            ))}
          </div>

          {selectedFile && (
            <div className="code-block" data-testid="workbench-file-viewer">
              <div className="code-block-header">
                <span className="mono">{selectedFile.path}</span>
                <div className="row-actions">
                  {selectedFile.redacted && <span className="badge badge-accent">Vault Redacted</span>}
                  {selectedFile.truncated && <span className="badge badge-warn">Truncated</span>}
                </div>
              </div>
              {selectedFile.binary ? (
                <div style={{ padding: 12 }} className="field-hint mono">
                  Binary file ({selectedFile.mime_hint || 'application/octet-stream'}, {selectedFile.size_bytes} bytes)
                  — preview disabled.
                </div>
              ) : (
                <pre>
                  <code>{selectedFile.content || ''}</code>
                </pre>
              )}
            </div>
          )}
        </div>
      )}

      {tab === 'diff' && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }} data-testid="workbench-diff-tab">
          <div className="row-actions">
            <input
              className="input input-sm mono"
              aria-label="Worktree branch filter"
              placeholder="Working tree (or enter worktree branch)"
              value={diffWorktree}
              onChange={(e) => setDiffWorktree(e.target.value)}
            />
            <button
              type="button"
              className="btn btn-sm"
              onClick={() => void loadDiff(diffWorktree.trim() ? { worktree: diffWorktree.trim() } : undefined)}
            >
              <GitBranchIcon size={14} />
              <span>Load Diff</span>
            </button>
          </div>
          <DiffViewer
            diff={diff?.diff || ''}
            files={diff?.files}
            truncated={diff?.truncated}
            redacted={diff?.redacted}
          />
        </div>
      )}

      {tab === 'checkpoints' && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }} data-testid="workbench-checkpoints-tab">
          <div className="row-actions" style={{ justifyContent: 'space-between' }}>
            <strong style={{ fontSize: 13.5 }}>Visual /rewind Timeline</strong>
            <button type="button" className="btn btn-sm" onClick={() => void loadCheckpoints()}>
              <RefreshIcon size={14} />
              <span>Refresh</span>
            </button>
          </div>

          {checkpoints.length === 0 ? (
            <p className="card-subtitle">No checkpoints captured for this session yet.</p>
          ) : (
            checkpoints.map((cp) => (
              <div key={cp.id} className="card card-compact" data-testid={`checkpoint-${cp.id}`}>
                <div className="card-header">
                  <div className="row-actions">
                    <HistoryIcon size={15} />
                    <strong className="mono">{cp.id}</strong>
                    <span className="badge">{cp.kind}</span>
                  </div>
                  <button type="button" className="btn btn-sm" onClick={() => void handlePreviewRewind(cp)}>
                    Preview Rewind
                  </button>
                </div>
                {cp.label && <div style={{ fontSize: 13 }}>{cp.label}</div>}
                <div className="row-actions mono field-hint">
                  {cp.diff_stat && <span>{cp.diff_stat}</span>}
                  <span>{cp.created_at.slice(0, 19).replace('T', ' ')}</span>
                </div>
              </div>
            ))
          )}

          {rewindPreview && (
            <div className="trusted-approval-card" data-testid="rewind-preview-card">
              <strong style={{ fontSize: 13.5 }}>Rewind Preview: {rewindPreview.checkpoint.id}</strong>
              <div className="diff-list">
                {rewindPreview.preview.lines.map((l, i) => (
                  <div key={i} className="mono" style={{ fontSize: 12 }}>
                    {l}
                  </div>
                ))}
              </div>
              <div className="row-actions" style={{ justifyContent: 'flex-end' }}>
                <button type="button" className="btn btn-sm" onClick={() => setRewindPreview(null)}>
                  Cancel
                </button>
                <button
                  type="button"
                  className="btn btn-primary btn-sm"
                  onClick={() =>
                    void onConfirmRewind(rewindPreview.checkpoint, rewindPreview.preview).then(() =>
                      setRewindPreview(null),
                    )
                  }
                >
                  Unlock &amp; Execute Rewind
                </button>
              </div>
            </div>
          )}
        </div>
      )}

      {tab === 'logs' && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }} data-testid="workbench-logs-tab">
          <div className="row-actions">
            <TerminalIcon size={15} />
            <strong style={{ fontSize: 13.5 }}>Redacted Tool Execution Logs</strong>
          </div>
          {toolLogs.length === 0 ? (
            <p className="card-subtitle">Tool outputs from this session will appear here in read-only redacted form.</p>
          ) : (
            toolLogs.map((log) => (
              <div key={log.id} className="code-block">
                <div className="code-block-header">
                  <span className="mono">{log.toolName || 'tool'}</span>
                  {log.isError && <span className="badge badge-danger">Error</span>}
                </div>
                <pre>
                  <code>{log.content}</code>
                </pre>
              </div>
            ))
          )}
        </div>
      )}
    </div>
  );
}
