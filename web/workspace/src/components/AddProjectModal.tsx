import { useEffect, useMemo, useState } from 'react';
import type { AuraWorkspaceClient } from '../api/client';
import type {
  NodeTarget,
  PersonaSummary,
  ProjectColor,
  ProjectFolderInput,
  ProjectFolderLocation,
  ProjectIcon,
  ProjectView,
  SandboxPosture,
  StationGrantChallengeResponse,
  ValidatePathResponse,
} from '../api/types';
import {
  PROJECT_COLORS,
  PROJECT_ICONS,
  ProjectGlyph,
  projectColorVar,
} from '../features/projects/projectUtils';
import {
  AlertTriangleIcon,
  CheckCircleIcon,
  FolderIcon,
  FolderPlusIcon,
  PlusIcon,
  ServerNodeIcon,
  TrashIcon,
  XIcon,
} from './Icons';
import { PasskeyModal } from './PasskeyModal';

const MAX_FOLDERS_PER_PROJECT = 8;
const MAX_INSTRUCTIONS_LEN = 8192;

interface DraftFolder {
  key: string;
  alias: string;
  location: ProjectFolderLocation;
  root_path?: string;
  device_id?: string;
  device_name?: string;
  workspace_alias?: string;
  read_only: boolean;
  is_primary: boolean;
  sandbox_posture?: SandboxPosture;
  is_git_repo?: boolean;
}

export interface AddProjectModalProps {
  open: boolean;
  client: AuraWorkspaceClient;
  deviceId: string;
  personas: PersonaSummary[];
  nodeTargets: NodeTarget[];
  initialNodeDeviceId?: string;
  onCreated: (project: ProjectView) => void;
  onOpenPairNode?: () => void;
  onClose: () => void;
}

export function AddProjectModal({
  open,
  client,
  deviceId,
  personas,
  nodeTargets,
  initialNodeDeviceId,
  onCreated,
  onOpenPairNode,
  onClose,
}: AddProjectModalProps) {
  const [name, setName] = useState('');
  const [slug, setSlug] = useState('');
  const [instructions, setInstructions] = useState('');
  const [defaultPersonaId, setDefaultPersonaId] = useState('');
  const [defaultModelRoute, setDefaultModelRoute] = useState('');
  const [color, setColor] = useState<ProjectColor>('cobalt');
  const [icon, setIcon] = useState<ProjectIcon>('folder');
  const [pinned, setPinned] = useState(false);

  const [folderTab, setFolderTab] = useState<ProjectFolderLocation>(
    initialNodeDeviceId ? 'node' : 'station',
  );
  const [draftFolders, setDraftFolders] = useState<DraftFolder[]>([]);

  const [stationPathInput, setStationPathInput] = useState('');
  const [stationAliasInput, setStationAliasInput] = useState('');
  const [stationReadOnly, setStationReadOnly] = useState(false);
  const [validatingPath, setValidatingPath] = useState(false);
  const [pathValidation, setPathValidation] = useState<ValidatePathResponse | null>(null);

  const [selectedNodeId, setSelectedNodeId] = useState(initialNodeDeviceId || '');
  const [approvingNodeAlias, setApprovingNodeAlias] = useState<string | null>(null);

  const [submitting, setSubmitting] = useState(false);
  const [pendingGrant, setPendingGrant] = useState<StationGrantChallengeResponse | null>(null);
  const [error, setError] = useState<string | null>(null);
  const [notice, setNotice] = useState<string | null>(null);

  useEffect(() => {
    if (!open) return;
    setName('');
    setSlug('');
    setInstructions('');
    setDefaultPersonaId('');
    setDefaultModelRoute('');
    setColor('cobalt');
    setIcon('folder');
    setPinned(false);
    setDraftFolders([]);
    setStationPathInput('');
    setStationAliasInput('');
    setStationReadOnly(false);
    setPathValidation(null);
    setError(null);
    setNotice(null);
    setPendingGrant(null);
    setFolderTab(initialNodeDeviceId ? 'node' : 'station');
    setSelectedNodeId(initialNodeDeviceId || '');
  }, [open, initialNodeDeviceId]);

  useEffect(() => {
    if (!open || selectedNodeId || nodeTargets.length === 0) return;
    setSelectedNodeId(nodeTargets[0].device_id);
  }, [open, selectedNodeId, nodeTargets]);

  const lockedHost = useMemo<{ location: ProjectFolderLocation; deviceId?: string } | null>(() => {
    if (draftFolders.length === 0) return null;
    const first = draftFolders[0];
    return { location: first.location, deviceId: first.device_id };
  }, [draftFolders]);

  const effectiveFolderTab: ProjectFolderLocation = lockedHost ? lockedHost.location : folderTab;
  const effectiveNodeId = lockedHost?.location === 'node' ? lockedHost.deviceId || '' : selectedNodeId;
  const selectedNode = useMemo(
    () => nodeTargets.find((n) => n.device_id === effectiveNodeId),
    [nodeTargets, effectiveNodeId],
  );

  if (!open) return null;

  const hasStationFolder = draftFolders.some((f) => f.location === 'station');
  const canAddMoreFolders = draftFolders.length < MAX_FOLDERS_PER_PROJECT;

  const validateStationPath = async (rawPath: string) => {
    const trimmed = rawPath.trim();
    if (!trimmed) {
      setPathValidation(null);
      return;
    }
    setValidatingPath(true);
    setError(null);
    try {
      const res = await client.validateProjectPath(trimmed);
      setPathValidation(res);
      if (res.valid) {
        if (res.suggested_alias && !stationAliasInput.trim()) {
          setStationAliasInput(res.suggested_alias);
        }
        if (res.suggested_name && !name.trim()) {
          setName(res.suggested_name);
        }
        if (res.suggested_slug && !slug.trim()) {
          setSlug(res.suggested_slug);
        }
      }
    } catch (err) {
      setPathValidation({
        valid: false,
        is_git_repo: false,
        error_code: 'validate_failed',
        reason: err instanceof Error ? err.message : 'Path validation failed',
      });
    } finally {
      setValidatingPath(false);
    }
  };

  const handleBrowseStationFolder = async () => {
    if (!client.bridge.pickWorkspaceFolder) return;
    setError(null);
    try {
      const picked = await client.bridge.pickWorkspaceFolder();
      if (!picked) return;
      setStationPathInput(picked);
      setStationAliasInput('');
      await validateStationPath(picked);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Unable to open folder picker');
    }
  };

  const handleAddStationDraft = () => {
    if (!canAddMoreFolders) return;
    if (!pathValidation?.valid || !pathValidation.canonical_path) {
      setError('Validate a valid Primary Station folder path before attaching.');
      return;
    }
    const canonical = pathValidation.canonical_path;
    const alias = (stationAliasInput.trim() || pathValidation.suggested_alias || 'workspace').toLowerCase();
    if (draftFolders.some((f) => f.alias === alias)) {
      setError(`Folder alias "${alias}" is already attached to this project.`);
      return;
    }
    if (draftFolders.some((f) => f.root_path === canonical)) {
      setError('This Station folder is already attached.');
      return;
    }
    setError(null);
    setDraftFolders((prev) => [
      ...prev,
      {
        key: `station:${canonical}`,
        alias,
        location: 'station',
        root_path: canonical,
        read_only: stationReadOnly,
        is_primary: prev.length === 0,
        sandbox_posture: pathValidation.sandbox_posture,
        is_git_repo: pathValidation.is_git_repo,
      },
    ]);
    setStationPathInput('');
    setStationAliasInput('');
    setStationReadOnly(false);
    setPathValidation(null);
  };

  const handleAttachNodeFolder = (node: NodeTarget, workspaceAlias: string, readOnly: boolean) => {
    if (!canAddMoreFolders) return;
    if (lockedHost && (lockedHost.location !== 'node' || lockedHost.deviceId !== node.device_id)) {
      setError('All folders in a project must reside on the same execution host.');
      return;
    }
    if (draftFolders.some((f) => f.device_id === node.device_id && f.workspace_alias === workspaceAlias)) {
      setError(`Shared folder "${workspaceAlias}" is already attached.`);
      return;
    }
    setError(null);
    if (!name.trim()) {
      setName(`${node.name} · ${workspaceAlias}`);
    }
    setDraftFolders((prev) => [
      ...prev,
      {
        key: `node:${node.device_id}:${workspaceAlias}`,
        alias: workspaceAlias,
        location: 'node',
        device_id: node.device_id,
        device_name: node.name,
        workspace_alias: workspaceAlias,
        read_only: readOnly,
        is_primary: prev.length === 0,
        sandbox_posture: node.sandbox_posture,
      },
    ]);
  };

  const handleApproveNodeFolder = async (nodeId: string, workspaceAlias: string) => {
    setApprovingNodeAlias(`${nodeId}:${workspaceAlias}`);
    setError(null);
    try {
      const res = await client.approveNodeWorkspace(nodeId, workspaceAlias);
      setNotice(
        `Shared folder approval card opened (${res.approval_token_id || workspaceAlias}). Confirm it in Approvals Inbox.`,
      );
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to request shared folder approval');
    } finally {
      setApprovingNodeAlias(null);
    }
  };

  const buildFolderInputs = (): ProjectFolderInput[] =>
    draftFolders.map((f) =>
      f.location === 'station'
        ? {
            alias: f.alias,
            location: 'station',
            root_path: f.root_path,
            read_only: f.read_only,
            is_primary: f.is_primary,
          }
        : {
            alias: f.alias,
            location: 'node',
            device_id: f.device_id,
            workspace_alias: f.workspace_alias,
            read_only: f.read_only,
            is_primary: f.is_primary,
          },
    );

  const submitCreateWithoutBiometric = async () => {
    setSubmitting(true);
    setError(null);
    try {
      const res = await client.createProject({
        name: name.trim(),
        slug: slug.trim() || undefined,
        instructions: instructions.trim() || undefined,
        default_persona_id: defaultPersonaId || undefined,
        default_model_route: defaultModelRoute.trim() || undefined,
        color,
        icon,
        pinned,
        folders: draftFolders.length > 0 ? buildFolderInputs() : undefined,
      });
      onCreated(res.project);
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to create project');
    } finally {
      setSubmitting(false);
    }
  };

  const submitCreateWithStationUnlock = async () => {
    if (!pendingGrant) return;
    const folderInputs = buildFolderInputs();
    const challenge = pendingGrant.unlock_challenge;

    const proof = await client.bridge.signUnlockChallenge({
      domain: 'operation',
      nonce: challenge.nonce,
      deviceId: challenge.device_id || deviceId,
      operationId: challenge.operation_id || 'projects.approve_station_folder',
      requestDigest: pendingGrant.request_digest,
      previewDigest: pendingGrant.preview_digest,
      webauthnOptions: challenge.webauthn_options,
    });

    const res = await client.createProject({
      name: name.trim(),
      slug: slug.trim() || undefined,
      instructions: instructions.trim() || undefined,
      default_persona_id: defaultPersonaId || undefined,
      default_model_route: defaultModelRoute.trim() || undefined,
      color,
      icon,
      pinned,
      folders: folderInputs,
      request_digest: pendingGrant.request_digest,
      preview_digest: pendingGrant.preview_digest,
      unlock_proof: proof,
    });
    setPendingGrant(null);
    onCreated(res.project);
    onClose();
  };

  const handleCreateClick = async () => {
    if (!name.trim()) {
      setError('Project name is required.');
      return;
    }
    if (instructions.length > MAX_INSTRUCTIONS_LEN) {
      setError(`Project instructions must be ${MAX_INSTRUCTIONS_LEN} characters or fewer.`);
      return;
    }
    setError(null);
    if (hasStationFolder) {
      setSubmitting(true);
      try {
        const stationFolders = draftFolders
          .filter((f) => f.location === 'station' && f.root_path)
          .map((f) => ({ root_path: f.root_path!, read_only: f.read_only }));
        const grant = await client.requestStationGrantChallenge({
          action: 'create_project',
          folders: stationFolders,
        });
        setPendingGrant(grant);
      } catch (err) {
        setError(err instanceof Error ? err.message : 'Failed to request Station grant challenge');
      } finally {
        setSubmitting(false);
      }
      return;
    }
    await submitCreateWithoutBiometric();
  };

  const stationPreviewLines = [
    ...draftFolders
      .filter((f) => f.location === 'station')
      .map(
        (f) =>
          `Folder: ${f.alias} (${f.root_path}) · ${f.read_only ? 'Read-Only' : 'Read-Write'} · ${f.sandbox_posture || 'host_os_core'}`,
      ),
    ...(pendingGrant ? [`Request Digest: sha256:${pendingGrant.request_digest.slice(0, 12)}`] : []),
  ];

  return (
    <div
      className="modal-backdrop"
      role="dialog"
      aria-modal="true"
      aria-labelledby="add-project-modal-title"
      data-testid="add-project-modal"
    >
      <div className="modal-panel" style={{ maxWidth: 660 }}>
        <div className="card-header">
          <div className="row-actions">
            <FolderPlusIcon size={18} />
            <div>
              <h2 id="add-project-modal-title" className="card-title">
                New Project
              </h2>
              <p className="card-subtitle">
                Organize chats with standing instructions and optional multi-root folders (0 to 8 on one host).
              </p>
            </div>
          </div>
          <button type="button" className="btn btn-ghost btn-icon" aria-label="Close modal" onClick={onClose}>
            <XIcon size={16} />
          </button>
        </div>

        {error && (
          <div className="banner banner-danger" role="alert">
            <span>{error}</span>
          </div>
        )}
        {notice && (
          <div className="banner banner-success" role="status">
            <span>{notice}</span>
          </div>
        )}

        <div className="grid-2">
          <div className="field">
            <label className="field-label" htmlFor="project-name-input">
              Project Name
            </label>
            <input
              id="project-name-input"
              className="input input-sm"
              placeholder="e.g. Aura, Finances, Research"
              value={name}
              onChange={(e) => setName(e.target.value)}
            />
          </div>
          <div className="field">
            <label className="field-label" htmlFor="project-slug-input">
              Slug (optional)
            </label>
            <input
              id="project-slug-input"
              className="input input-sm mono"
              placeholder="auto-generated from name"
              value={slug}
              onChange={(e) => setSlug(e.target.value)}
            />
          </div>
        </div>

        <div className="field">
          <label className="field-label" htmlFor="project-instructions-input">
            <span>Project Instructions (optional)</span>
            <span className="field-hint mono">
              {instructions.length}/{MAX_INSTRUCTIONS_LEN}
            </span>
          </label>
          <textarea
            id="project-instructions-input"
            className="textarea"
            rows={3}
            maxLength={MAX_INSTRUCTIONS_LEN}
            placeholder="Standing context injected into owner turns for this project (screened for secrets)..."
            value={instructions}
            onChange={(e) => setInstructions(e.target.value)}
          />
        </div>

        <div className="grid-2">
          <div className="field">
            <label className="field-label" htmlFor="project-persona-select">
              Default Persona
            </label>
            <select
              id="project-persona-select"
              className="select select-sm"
              value={defaultPersonaId}
              onChange={(e) => setDefaultPersonaId(e.target.value)}
            >
              <option value="">Workspace Default</option>
              {personas.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.name}
                </option>
              ))}
            </select>
          </div>
          <div className="field">
            <label className="field-label" htmlFor="project-model-route-input">
              Default Model Route (optional)
            </label>
            <input
              id="project-model-route-input"
              className="input input-sm mono"
              placeholder="e.g. default, deep, fast"
              value={defaultModelRoute}
              onChange={(e) => setDefaultModelRoute(e.target.value)}
            />
          </div>
        </div>

        <div className="grid-2">
          <div className="field">
            <span className="field-label">Accent Color</span>
            <div className="color-swatch-row" role="radiogroup" aria-label="Project accent color">
              {PROJECT_COLORS.map((c) => (
                <button
                  key={c.id}
                  type="button"
                  role="radio"
                  aria-checked={color === c.id}
                  className={`color-swatch-btn ${color === c.id ? 'selected' : ''}`}
                  onClick={() => setColor(c.id)}
                >
                  <span className="color-dot" style={{ background: projectColorVar(c.id) }} />
                  <span>{c.label}</span>
                </button>
              ))}
            </div>
          </div>

          <div className="field">
            <span className="field-label">Icon</span>
            <div className="color-swatch-row" role="radiogroup" aria-label="Project icon">
              {PROJECT_ICONS.map((ic) => (
                <button
                  key={ic.id}
                  type="button"
                  role="radio"
                  aria-checked={icon === ic.id}
                  className={`color-swatch-btn ${icon === ic.id ? 'selected' : ''}`}
                  onClick={() => setIcon(ic.id)}
                >
                  <ProjectGlyph icon={ic.id} color={color} size={14} />
                  <span>{ic.label}</span>
                </button>
              ))}
            </div>
          </div>
        </div>

        <label className="row-actions" style={{ cursor: 'pointer' }}>
          <input type="checkbox" checked={pinned} onChange={(e) => setPinned(e.target.checked)} />
          <span style={{ fontSize: 13 }}>Pin project to top of sidebar</span>
        </label>

        <div className="card card-compact" style={{ gap: 10 }}>
          <div className="card-header">
            <div>
              <strong style={{ fontSize: 13.5 }}>Workspace Folders (optional · {draftFolders.length}/{MAX_FOLDERS_PER_PROJECT})</strong>
              <p className="field-hint" style={{ margin: '2px 0 0' }}>
                Leave empty for a non-coding project (instant creation, no hardware prompt), or attach folders on one
                host.
              </p>
            </div>
            <div className="segmented" role="group" aria-label="Folder host type">
              <button
                type="button"
                className="segmented-btn"
                aria-pressed={effectiveFolderTab === 'station'}
                disabled={lockedHost !== null && lockedHost.location !== 'station'}
                onClick={() => setFolderTab('station')}
              >
                Primary Station
              </button>
              <button
                type="button"
                className="segmented-btn"
                aria-pressed={effectiveFolderTab === 'node'}
                disabled={lockedHost !== null && lockedHost.location !== 'node'}
                onClick={() => setFolderTab('node')}
              >
                Remote Node
              </button>
            </div>
          </div>

          {lockedHost && (
            <div className="field-hint">
              Host locked to{' '}
              <strong>
                {lockedHost.location === 'station'
                  ? 'Primary Station'
                  : selectedNode?.name || lockedHost.deviceId}
              </strong>
              . Remove attached folders to choose a different host.
            </div>
          )}

          {draftFolders.length > 0 && (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }} data-testid="draft-folders-list">
              {draftFolders.map((f) => (
                <div
                  key={f.key}
                  className="row-actions"
                  style={{
                    justifyContent: 'space-between',
                    padding: '6px 10px',
                    borderRadius: 8,
                    background: 'var(--bg-subtle)',
                    border: '1px solid var(--border-subtle)',
                  }}
                >
                  <div className="row-actions" style={{ gap: 6, minWidth: 0 }}>
                    <FolderIcon size={14} />
                    <strong className="mono" style={{ fontSize: 12.5 }}>
                      {f.alias}
                    </strong>
                    <span className="mono field-hint" style={{ overflow: 'hidden', textOverflow: 'ellipsis' }}>
                      {f.location === 'station' ? f.root_path : `${f.device_name || f.device_id} · ${f.workspace_alias}`}
                    </span>
                    {f.is_primary && <span className="badge badge-accent">Primary</span>}
                    <span className="badge mono">{f.read_only ? 'RO' : 'RW'}</span>
                  </div>
                  <div className="row-actions" style={{ gap: 4 }}>
                    {!f.is_primary && (
                      <button
                        type="button"
                        className="btn btn-ghost btn-sm"
                        onClick={() =>
                          setDraftFolders((prev) => prev.map((item) => ({ ...item, is_primary: item.key === f.key })))
                        }
                      >
                        Set Primary
                      </button>
                    )}
                    <button
                      type="button"
                      className="btn btn-ghost btn-sm"
                      onClick={() =>
                        setDraftFolders((prev) =>
                          prev.map((item) => (item.key === f.key ? { ...item, read_only: !item.read_only } : item)),
                        )
                      }
                    >
                      {f.read_only ? 'Make RW' : 'Make RO'}
                    </button>
                    <button
                      type="button"
                      className="btn btn-ghost btn-icon"
                      aria-label={`Remove folder ${f.alias}`}
                      onClick={() =>
                        setDraftFolders((prev) => {
                          const next = prev.filter((item) => item.key !== f.key);
                          if (next.length > 0 && !next.some((item) => item.is_primary)) {
                            next[0] = { ...next[0], is_primary: true };
                          }
                          return next;
                        })
                      }
                    >
                      <TrashIcon size={14} />
                    </button>
                  </div>
                </div>
              ))}
            </div>
          )}

          {canAddMoreFolders && effectiveFolderTab === 'station' && (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
              <div className="row-actions">
                {client.bridge.pickWorkspaceFolder && (
                  <button
                    type="button"
                    className="btn btn-sm"
                    data-testid="browse-station-folder-btn"
                    onClick={() => void handleBrowseStationFolder()}
                  >
                    <FolderIcon size={14} />
                    <span>Browse Folder…</span>
                  </button>
                )}
                <input
                  className="input input-sm mono"
                  aria-label="Station folder path"
                  data-testid="station-folder-path-input"
                  placeholder="/srv/repos/aura"
                  value={stationPathInput}
                  onChange={(e) => {
                    setStationPathInput(e.target.value);
                    setPathValidation(null);
                  }}
                  style={{ flex: 1 }}
                />
                <button
                  type="button"
                  className="btn btn-sm"
                  data-testid="validate-station-path-btn"
                  disabled={validatingPath || !stationPathInput.trim()}
                  onClick={() => void validateStationPath(stationPathInput)}
                >
                  {validatingPath ? 'Validating…' : 'Validate Path'}
                </button>
              </div>

              {pathValidation && (
                <div
                  className={`banner ${pathValidation.valid ? 'banner-success' : 'banner-danger'}`}
                  data-testid="station-path-validation-result"
                >
                  {pathValidation.valid ? (
                    <div className="row-actions" style={{ gap: 8 }}>
                      <CheckCircleIcon size={15} />
                      <code className="mono" style={{ fontSize: 12.5 }}>
                        {pathValidation.canonical_path}
                      </code>
                      {pathValidation.is_git_repo && <span className="badge badge-accent">Git Repo</span>}
                      {pathValidation.sandbox_posture && (
                        <span className="badge mono">{pathValidation.sandbox_posture}</span>
                      )}
                    </div>
                  ) : (
                    <div className="row-actions" style={{ gap: 8 }}>
                      <AlertTriangleIcon size={15} />
                      <span>
                        <code className="mono">{pathValidation.error_code || 'invalid_path'}</code>:{' '}
                        {pathValidation.reason || 'Path rejected'}
                      </span>
                    </div>
                  )}
                </div>
              )}

              {pathValidation?.valid && (
                <div className="row-actions">
                  <input
                    className="input input-sm mono"
                    aria-label="Folder alias"
                    placeholder="alias (e.g. code, docs)"
                    value={stationAliasInput}
                    onChange={(e) => setStationAliasInput(e.target.value)}
                    style={{ maxWidth: 180 }}
                  />
                  <label className="row-actions" style={{ gap: 5, cursor: 'pointer' }}>
                    <input
                      type="checkbox"
                      aria-label="Folder read-only"
                      checked={stationReadOnly}
                      onChange={(e) => setStationReadOnly(e.target.checked)}
                    />
                    <span style={{ fontSize: 12.5 }}>Read-Only</span>
                  </label>
                  <button
                    type="button"
                    className="btn btn-primary btn-sm"
                    data-testid="add-draft-station-folder-btn"
                    onClick={handleAddStationDraft}
                  >
                    <PlusIcon size={14} />
                    <span>Attach Folder</span>
                  </button>
                </div>
              )}
            </div>
          )}

          {canAddMoreFolders && effectiveFolderTab === 'node' && (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }} data-testid="remote-node-folder-picker">
              {nodeTargets.length === 0 ? (
                <div className="row-actions" style={{ justifyContent: 'space-between' }}>
                  <span className="field-hint">No paired Remote Nodes yet.</span>
                  {onOpenPairNode && (
                    <button type="button" className="btn btn-sm" onClick={onOpenPairNode}>
                      + Pair Node
                    </button>
                  )}
                </div>
              ) : (
                <>
                  <div className="row-actions" style={{ justifyContent: 'space-between' }}>
                    <select
                      className="select select-sm"
                      aria-label="Remote Node"
                      value={effectiveNodeId}
                      disabled={lockedHost?.location === 'node'}
                      onChange={(e) => setSelectedNodeId(e.target.value)}
                      style={{ flex: 1 }}
                    >
                      {nodeTargets.map((n) => (
                        <option key={n.device_id} value={n.device_id}>
                          {n.name} ({n.online ? 'Online' : 'Offline'})
                        </option>
                      ))}
                    </select>
                    {onOpenPairNode && (
                      <button type="button" className="btn btn-sm" onClick={onOpenPairNode}>
                        + Pair Node
                      </button>
                    )}
                  </div>

                  {selectedNode && (
                    <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
                      {(selectedNode.workspaces || []).length === 0 ? (
                        <span className="field-hint">No shared folders advertised by {selectedNode.name}.</span>
                      ) : (
                        selectedNode.workspaces.map((ws) => {
                          const alreadyAdded = draftFolders.some(
                            (f) => f.device_id === selectedNode.device_id && f.workspace_alias === ws.workspace_alias,
                          );
                          return (
                            <div
                              key={ws.workspace_alias}
                              className="row-actions"
                              style={{
                                justifyContent: 'space-between',
                                padding: '6px 10px',
                                borderRadius: 8,
                                background: 'var(--bg-subtle)',
                                border: '1px solid var(--border-subtle)',
                              }}
                            >
                              <div className="row-actions" style={{ gap: 6 }}>
                                <ServerNodeIcon size={14} />
                                <strong className="mono">{ws.workspace_alias}</strong>
                                <span className="mono field-hint">{ws.root_path}</span>
                                <span className="badge mono">{ws.read_only ? 'RO' : 'RW'}</span>
                                {!ws.owner_enabled && <span className="badge badge-warn">Pending Approval</span>}
                              </div>
                              {ws.owner_enabled ? (
                                <button
                                  type="button"
                                  className="btn btn-sm"
                                  data-testid={`attach-node-folder-${ws.workspace_alias}`}
                                  disabled={alreadyAdded}
                                  onClick={() =>
                                    handleAttachNodeFolder(selectedNode, ws.workspace_alias, ws.read_only)
                                  }
                                >
                                  {alreadyAdded ? 'Attached' : 'Attach'}
                                </button>
                              ) : (
                                <button
                                  type="button"
                                  className="btn btn-primary btn-sm"
                                  disabled={approvingNodeAlias === `${selectedNode.device_id}:${ws.workspace_alias}`}
                                  onClick={() => void handleApproveNodeFolder(selectedNode.device_id, ws.workspace_alias)}
                                >
                                  Approve Folder
                                </button>
                              )}
                            </div>
                          );
                        })
                      )}
                    </div>
                  )}
                </>
              )}
            </div>
          )}
        </div>

        <div className="row-actions" style={{ justifyContent: 'flex-end' }}>
          <button type="button" className="btn" onClick={onClose} disabled={submitting}>
            Cancel
          </button>
          <button
            type="button"
            className="btn btn-primary"
            data-testid="submit-create-project-btn"
            disabled={submitting || !name.trim()}
            onClick={() => void handleCreateClick()}
          >
            <span>{hasStationFolder ? 'Verify & Create Project' : 'Create Project'}</span>
          </button>
        </div>
      </div>

      <PasskeyModal
        open={pendingGrant !== null}
        title="Confirm Station Folder Access"
        description="Fresh hardware Passkey or device confirmation is required to grant Primary Station folder access to this project."
        domainLabel="aura-operation-unlock-v1"
        previewLines={stationPreviewLines}
        confirmLabel="Verify & Create Project"
        onConfirm={submitCreateWithStationUnlock}
        onCancel={() => setPendingGrant(null)}
      />
    </div>
  );
}
