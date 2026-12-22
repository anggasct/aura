import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import type { AuraWorkspaceClient } from '../../api/client';
import type {
  OperationPreviewResponse,
  ProjectFolderView,
  ProjectView,
  WorkspaceCheckpoint,
  WorkspaceDiffResponse,
  WorkspaceFileResponse,
  WorkspaceTreeResponse,
} from '../../api/types';
import { DiffViewer } from '../../components/DiffViewer';
import {
  CheckCircleIcon,
  ChevronDownIcon,
  ChevronRightIcon,
  CopyIcon,
  FileCodeIcon,
  FolderIcon,
  FolderPlusIcon,
  GitBranchIcon,
  HistoryIcon,
  RefreshIcon,
  TerminalIcon,
} from '../../components/Icons';
import { MarkdownRenderer } from '../../components/MarkdownRenderer';
import { PhaseProgress } from '../../components/PhaseProgress';
import type { ChatTimelineItem } from '../chat/ChatWorkspace';
import { sortProjectFolders } from '../projects/projectUtils';

export type WorkbenchTab = 'files' | 'diff' | 'checkpoints' | 'logs';

export function isMarkdownFilePath(filePath: string): boolean {
  return /\.(md|markdown|mdx)$/i.test(filePath.trim());
}

interface CodingWorkbenchProps {
  client: AuraWorkspaceClient;
  sessionId: string;
  activeProject?: ProjectView | null;
  initialTab?: WorkbenchTab;
  initialWorktreeBranch?: string;
  toolLogs: ChatTimelineItem[];
  onConfirmRewind: (checkpoint: WorkspaceCheckpoint, preview: OperationPreviewResponse) => Promise<void>;
  onAttachFolder?: () => void;
  onCreateProject?: () => void;
}

interface FolderTreeState {
  path: string;
  tree: WorkspaceTreeResponse | null;
  loading: boolean;
}

export function CodingWorkbench({
  client,
  sessionId,
  activeProject = null,
  initialTab = 'files',
  initialWorktreeBranch = '',
  toolLogs,
  onConfirmRewind,
  onAttachFolder,
  onCreateProject,
}: CodingWorkbenchProps) {
  const [tab, setTab] = useState<WorkbenchTab>(initialTab);
  const [expandedFolders, setExpandedFolders] = useState<Record<string, boolean>>({});
  const [folderTrees, setFolderTrees] = useState<Record<string, FolderTreeState>>({});
  const [selectedFile, setSelectedFile] = useState<{ folderAlias: string; file: WorkspaceFileResponse } | null>(null);
  const [fileViewMode, setFileViewMode] = useState<'preview' | 'raw'>('preview');
  const [fileCopied, setFileCopied] = useState(false);
  const copyTimerRef = useRef<number | null>(null);
  const [diffFolder, setDiffFolder] = useState('');
  const [diff, setDiff] = useState<WorkspaceDiffResponse | null>(null);
  const [diffWorktree, setDiffWorktree] = useState(initialWorktreeBranch);
  const [checkpointsFolder, setCheckpointsFolder] = useState('');
  const [checkpoints, setCheckpoints] = useState<WorkspaceCheckpoint[]>([]);
  const [rewindPreview, setRewindPreview] = useState<{
    checkpoint: WorkspaceCheckpoint;
    preview: OperationPreviewResponse;
  } | null>(null);
  const [phase, setPhase] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  const folders = useMemo(
    () => (activeProject ? sortProjectFolders(activeProject.folders) : []),
    [activeProject],
  );
  const hasFolders = Boolean(activeProject && folders.length > 0);
  const primaryAlias = folders[0]?.alias || '';

  useEffect(() => {
    return () => {
      if (copyTimerRef.current !== null) {
        window.clearTimeout(copyTimerRef.current);
      }
    };
  }, []);

  const handleCopyFileContent = useCallback(async (content: string) => {
    try {
      if (!navigator.clipboard || typeof navigator.clipboard.writeText !== 'function') {
        return;
      }
      await navigator.clipboard.writeText(content);
      setFileCopied(true);
      if (copyTimerRef.current !== null) {
        window.clearTimeout(copyTimerRef.current);
      }
      copyTimerRef.current = window.setTimeout(() => {
        setFileCopied(false);
        copyTimerRef.current = null;
      }, 1600);
    } catch {
      /* ignore clipboard permission errors */
    }
  }, []);

  const selectedFileIsMarkdown = Boolean(
    selectedFile && !selectedFile.file.binary && isMarkdownFilePath(selectedFile.file.path),
  );

  useEffect(() => {
    if (!selectedFile) return;
    setFileCopied(false);
    setFileViewMode(isMarkdownFilePath(selectedFile.file.path) ? 'preview' : 'raw');
  }, [selectedFile]);

  useEffect(() => {
    setTab(initialTab);
  }, [initialTab]);

  useEffect(() => {
    if (initialWorktreeBranch) {
      setDiffWorktree(initialWorktreeBranch);
      setTab('diff');
    }
  }, [initialWorktreeBranch]);

  useEffect(() => {
    setFolderTrees({});
    setSelectedFile(null);
    setDiff(null);
    setCheckpoints([]);
    setError(null);
    if (primaryAlias) {
      setExpandedFolders({ [primaryAlias]: true });
      setDiffFolder(primaryAlias);
      setCheckpointsFolder('');
    } else {
      setExpandedFolders({});
      setDiffFolder('');
      setCheckpointsFolder('');
    }
  }, [activeProject?.id, primaryAlias]);

  const loadFolderTree = useCallback(
    async (folderAlias: string, path: string) => {
      if (!activeProject) return;
      setError(null);
      setFolderTrees((prev) => ({
        ...prev,
        [folderAlias]: {
          path,
          tree: prev[folderAlias]?.tree || null,
          loading: true,
        },
      }));
      try {
        const res = await client.getWorkspaceTree(path, 3, {
          projectId: activeProject.id,
          folder: folderAlias,
        });
        setFolderTrees((prev) => ({
          ...prev,
          [folderAlias]: { path, tree: res, loading: false },
        }));
      } catch (err) {
        setFolderTrees((prev) => ({
          ...prev,
          [folderAlias]: {
            path,
            tree: prev[folderAlias]?.tree || null,
            loading: false,
          },
        }));
        setError(err instanceof Error ? err.message : 'Failed to list workspace files');
      }
    },
    [client, activeProject],
  );

  const loadFile = async (folderAlias: string, path: string) => {
    if (!activeProject) return;
    setError(null);
    setPhase(`Reading ${folderAlias}/${path}`);
    try {
      const res = await client.getWorkspaceFile(path, {
        projectId: activeProject.id,
        folder: folderAlias,
      });
      setSelectedFile({ folderAlias, file: res });
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Unable to inspect file');
    } finally {
      setPhase(null);
    }
  };

  const activeProjectId = activeProject?.id || '';
  const diffAbortRef = useRef<AbortController | null>(null);
  const lastDiffWorktreeRef = useRef(diffWorktree);

  const loadDiff = useCallback(
    async (folderAlias: string, opts?: { checkpointId?: string; worktree?: string }) => {
      if (!activeProjectId || !folderAlias) return;
      diffAbortRef.current?.abort();
      const controller = new AbortController();
      diffAbortRef.current = controller;
      setError(null);
      setPhase(`Loading diff for ${folderAlias}`);
      try {
        const res = await client.getWorkspaceDiff({
          projectId: activeProjectId,
          folder: folderAlias,
          checkpointId: opts?.checkpointId,
          worktree: opts?.worktree,
          signal: controller.signal,
        });
        if (!controller.signal.aborted) {
          setDiff(res);
        }
      } catch (err) {
        if (controller.signal.aborted) {
          return;
        }
        setError(err instanceof Error ? err.message : 'Failed to load workspace diff');
      } finally {
        if (diffAbortRef.current === controller) {
          diffAbortRef.current = null;
          setPhase(null);
        }
      }
    },
    [client, activeProjectId],
  );

  useEffect(() => {
    return () => {
      diffAbortRef.current?.abort();
      diffAbortRef.current = null;
    };
  }, []);

  const loadCheckpoints = useCallback(
    async (folderAlias?: string) => {
      if (!sessionId || !activeProjectId) return;
      setError(null);
      setPhase('Loading session checkpoints');
      try {
        const list = await client.listWorkspaceCheckpoints(sessionId, {
          projectId: activeProjectId,
          folder: folderAlias || undefined,
        });
        setCheckpoints(list);
      } catch (err) {
        setError(err instanceof Error ? err.message : 'Failed to load checkpoints');
      } finally {
        setPhase(null);
      }
    },
    [client, sessionId, activeProjectId],
  );

  useEffect(() => {
    if (!hasFolders || !activeProjectId || tab !== 'files') return;
    if (primaryAlias && !folderTrees[primaryAlias]) {
      void loadFolderTree(primaryAlias, '');
    }
  }, [hasFolders, activeProjectId, tab, primaryAlias, folderTrees, loadFolderTree]);

  const effectiveDiffFolder = diffFolder || primaryAlias;

  useEffect(() => {
    if (!hasFolders || !activeProjectId || tab !== 'diff') {
      diffAbortRef.current?.abort();
      diffAbortRef.current = null;
      return;
    }
    if (!effectiveDiffFolder) return;
    const worktreeChanged = lastDiffWorktreeRef.current !== diffWorktree;
    if (!worktreeChanged) {
      void loadDiff(effectiveDiffFolder, diffWorktree ? { worktree: diffWorktree } : undefined);
      return;
    }
    const timer = setTimeout(() => {
      lastDiffWorktreeRef.current = diffWorktree;
      void loadDiff(effectiveDiffFolder, diffWorktree ? { worktree: diffWorktree } : undefined);
    }, 250);
    return () => clearTimeout(timer);
  }, [hasFolders, activeProjectId, tab, effectiveDiffFolder, diffWorktree, loadDiff]);

  useEffect(() => {
    if (!hasFolders || !activeProjectId || tab !== 'checkpoints') return;
    void loadCheckpoints(checkpointsFolder || undefined);
  }, [hasFolders, activeProjectId, tab, checkpointsFolder, loadCheckpoints]);

  const handleToggleFolderRoot = (folder: ProjectFolderView) => {
    const nextExpanded = !expandedFolders[folder.alias];
    setExpandedFolders((prev) => ({ ...prev, [folder.alias]: nextExpanded }));
    if (nextExpanded && !folderTrees[folder.alias]) {
      void loadFolderTree(folder.alias, '');
    }
  };

  const handlePreviewRewind = async (cp: WorkspaceCheckpoint) => {
    setError(null);
    setPhase(`Previewing checkpoint restore…`);
    try {
      const preview = await client.previewOperation('sessions.rewind', { target: cp.id }, sessionId);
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
              { id: 'checkpoints', label: 'Checkpoints' },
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
        <span className="badge">Read-Only View</span>
      </div>

      {phase && <PhaseProgress label={phase} />}
      {error && (
        <div className="banner banner-danger" role="alert">
          <span>{error}</span>
        </div>
      )}

      {!hasFolders && tab !== 'logs' ? (
        <div className="workbench-empty-card" data-testid="workbench-empty-state">
          <div className="row-actions">
            <FolderPlusIcon size={18} />
            <strong style={{ fontSize: 14 }}>
              {activeProject ? `${activeProject.name} has no attached folders` : 'General Chat (No Project Folder)'}
            </strong>
          </div>
          <p className="card-subtitle" style={{ margin: 0 }}>
            {activeProject
              ? 'Attach a folder to this project to inspect files & diffs, or keep it folder-free for non-coding work.'
              : 'General chats stay isolated from host files. Switch to a Project or create one with attached folders to use Coding Workbench.'}
          </p>
          <div className="row-actions">
            {activeProject && onAttachFolder && (
              <button
                type="button"
                className="btn btn-primary btn-sm"
                data-testid="workbench-attach-folder-cta"
                onClick={onAttachFolder}
              >
                <FolderPlusIcon size={14} />
                <span>Attach Folder</span>
              </button>
            )}
            {!activeProject && onCreateProject && (
              <button
                type="button"
                className="btn btn-primary btn-sm"
                data-testid="workbench-create-project-cta"
                onClick={onCreateProject}
              >
                <FolderPlusIcon size={14} />
                <span>+ New Project</span>
              </button>
            )}
          </div>
        </div>
      ) : null}

      {hasFolders && tab === 'files' && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }} data-testid="workbench-multi-root-tree">
          {folders.map((folder) => {
            const isExpanded = Boolean(expandedFolders[folder.alias]);
            const state = folderTrees[folder.alias];
            const currentPath = state?.path || '';
            const entries = state?.tree?.entries || [];

            return (
              <div
                key={folder.id}
                className="workbench-root-section"
                data-testid={`workbench-folder-root-${folder.alias}`}
              >
                <div className="workbench-root-header">
                  <button
                    type="button"
                    className="workbench-root-toggle"
                    aria-expanded={isExpanded}
                    onClick={() => handleToggleFolderRoot(folder)}
                  >
                    {isExpanded ? <ChevronDownIcon size={14} /> : <ChevronRightIcon size={14} />}
                    <FolderIcon size={14} />
                    <span className="mono">{folder.alias}</span>
                    {folder.is_primary && <span className="badge badge-accent">Primary</span>}
                    <span className={`badge mono ${folder.read_only ? '' : 'badge-success'}`}>
                      {folder.read_only ? 'RO' : 'RW'}
                    </span>
                  </button>
                  <div className="row-actions" style={{ gap: 4 }}>
                    {isExpanded && currentPath && (
                      <button
                        type="button"
                        className="btn btn-ghost btn-sm"
                        onClick={() => {
                          const parent = currentPath.split('/').slice(0, -1).join('/');
                          void loadFolderTree(folder.alias, parent);
                        }}
                      >
                        Up
                      </button>
                    )}
                    <button
                      type="button"
                      className="btn btn-ghost btn-icon"
                      style={{ minWidth: 26, minHeight: 26 }}
                      aria-label={`Refresh ${folder.alias}`}
                      onClick={() => {
                        setExpandedFolders((prev) => ({ ...prev, [folder.alias]: true }));
                        void loadFolderTree(folder.alias, currentPath);
                      }}
                    >
                      <RefreshIcon size={13} />
                    </button>
                  </div>
                </div>

                {isExpanded && (
                  <div className="workbench-root-body">
                    {currentPath && (
                      <span className="mono field-hint" style={{ padding: '0 6px' }}>
                        {folder.alias}/{currentPath}
                      </span>
                    )}
                    {state?.loading ? (
                      <span className="field-hint" style={{ padding: '4px 6px' }}>
                        Loading…
                      </span>
                    ) : entries.length === 0 ? (
                      <span className="field-hint" style={{ padding: '4px 6px' }}>
                        Empty directory
                      </span>
                    ) : (
                      entries.map((entry) => (
                        <button
                          key={`${folder.alias}:${entry.path}`}
                          type="button"
                          className={`tree-row ${
                            selectedFile?.folderAlias === folder.alias && selectedFile.file.path === entry.path
                              ? 'selected'
                              : ''
                          }`}
                          onClick={() => {
                            if (entry.kind === 'dir') {
                              void loadFolderTree(folder.alias, entry.path);
                            } else {
                              void loadFile(folder.alias, entry.path);
                            }
                          }}
                        >
                          {entry.kind === 'dir' ? <FolderIcon size={15} /> : <FileCodeIcon size={15} />}
                          <span className="mono">{entry.name}</span>
                        </button>
                      ))
                    )}
                  </div>
                )}
              </div>
            );
          })}

          {selectedFile && (
            <div className="code-block" data-testid="workbench-file-viewer">
              <div className="code-block-header">
                <span className="mono" style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                  {selectedFile.folderAlias}/{selectedFile.file.path}
                </span>
                <div className="row-actions" style={{ flexShrink: 0, gap: 6 }}>
                  {selectedFileIsMarkdown && (
                    <div
                      className="workbench-mode-toggle"
                      role="group"
                      aria-label="Markdown view mode"
                      data-testid="workbench-md-mode-toggle"
                    >
                      <button
                        type="button"
                        className={`workbench-mode-btn ${fileViewMode === 'preview' ? 'active' : ''}`}
                        aria-pressed={fileViewMode === 'preview'}
                        onClick={() => setFileViewMode('preview')}
                      >
                        Preview
                      </button>
                      <button
                        type="button"
                        className={`workbench-mode-btn ${fileViewMode === 'raw' ? 'active' : ''}`}
                        aria-pressed={fileViewMode === 'raw'}
                        onClick={() => setFileViewMode('raw')}
                      >
                        Raw
                      </button>
                    </div>
                  )}
                  {!selectedFile.file.binary && (
                    <button
                      type="button"
                      className="btn btn-ghost btn-sm"
                      style={{ minHeight: 24, padding: '0 8px' }}
                      aria-label="Copy file content"
                      onClick={() => void handleCopyFileContent(selectedFile.file.content || '')}
                    >
                      {fileCopied ? <CheckCircleIcon size={13} /> : <CopyIcon size={13} />}
                      <span>{fileCopied ? 'Copied' : 'Copy'}</span>
                    </button>
                  )}
                  <span className="badge badge-accent">Redacted</span>
                  {selectedFile.file.truncated && <span className="badge badge-warn">Truncated</span>}
                </div>
              </div>
              {selectedFile.file.binary ? (
                <div style={{ padding: 12 }} className="field-hint mono">
                  Binary file ({selectedFile.file.mime_hint || 'application/octet-stream'}, {selectedFile.file.size_bytes}{' '}
                  bytes) — preview disabled.
                </div>
              ) : selectedFileIsMarkdown && fileViewMode === 'preview' ? (
                <div className="workbench-markdown-preview" data-testid="workbench-markdown-preview">
                  <MarkdownRenderer content={selectedFile.file.content || ''} />
                </div>
              ) : (
                <pre data-testid="workbench-raw-viewer">
                  <code>{selectedFile.file.content || ''}</code>
                </pre>
              )}
            </div>
          )}
        </div>
      )}

      {hasFolders && tab === 'diff' && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }} data-testid="workbench-diff-tab">
          <div className="row-actions">
            <select
              className="select select-sm mono"
              aria-label="Diff folder"
              data-testid="workbench-diff-folder-select"
              value={diffFolder || primaryAlias}
              onChange={(e) => setDiffFolder(e.target.value)}
              style={{ maxWidth: 160 }}
            >
              {folders.map((f) => (
                <option key={f.id} value={f.alias}>
                  {f.alias} [{f.read_only ? 'RO' : 'RW'}]
                </option>
              ))}
            </select>
            <input
              className="input input-sm mono"
              aria-label="Worktree branch filter"
              placeholder="Working tree (or worktree branch)"
              value={diffWorktree}
              onChange={(e) => setDiffWorktree(e.target.value)}
              style={{ flex: 1 }}
            />
            <button
              type="button"
              className="btn btn-sm"
              onClick={() =>
                void loadDiff(
                  diffFolder || primaryAlias,
                  diffWorktree.trim() ? { worktree: diffWorktree.trim() } : undefined,
                )
              }
            >
              <GitBranchIcon size={14} />
              <span>Load Diff</span>
            </button>
          </div>
          <DiffViewer
            diff={diff?.diff || ''}
            files={diff?.files}
            truncated={diff?.truncated}
            redacted={Boolean(diff)}
          />
        </div>
      )}

      {hasFolders && tab === 'checkpoints' && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }} data-testid="workbench-checkpoints-tab">
          <div className="row-actions" style={{ justifyContent: 'space-between' }}>
            <strong style={{ fontSize: 13.5 }}>Checkpoint Timeline</strong>
            <div className="row-actions" style={{ gap: 6 }}>
              <select
                className="select select-sm mono"
                aria-label="Checkpoints folder"
                data-testid="workbench-checkpoints-folder-select"
                value={checkpointsFolder}
                onChange={(e) => setCheckpointsFolder(e.target.value)}
                style={{ maxWidth: 150 }}
              >
                <option value="">All Folders</option>
                {folders.map((f) => (
                  <option key={f.id} value={f.alias}>
                    {f.alias}
                  </option>
                ))}
              </select>
              <button
                type="button"
                className="btn btn-sm"
                onClick={() => void loadCheckpoints(checkpointsFolder || undefined)}
              >
                <RefreshIcon size={14} />
                <span>Refresh</span>
              </button>
            </div>
          </div>

          {checkpoints.length === 0 ? (
            <p className="card-subtitle">No checkpoints captured for this session yet.</p>
          ) : (
            checkpoints.map((cp) => {
              const resolvedAlias =
                cp.folder_alias ||
                (cp.folder_id ? folders.find((f) => f.id === cp.folder_id)?.alias : undefined);
              return (
                <div key={cp.id} className="card card-compact" data-testid={`checkpoint-${cp.id}`}>
                  <div className="card-header">
                    <div className="row-actions">
                      <HistoryIcon size={15} />
                      <strong className="mono">{cp.id}</strong>
                      <span className="badge">{cp.kind}</span>
                      {resolvedAlias && <span className="badge badge-accent mono">{resolvedAlias}</span>}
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
              );
            })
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
