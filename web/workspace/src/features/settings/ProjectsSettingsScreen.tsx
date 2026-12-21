import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import type { AuraWorkspaceClient } from '../../api/client';
import type {
  NodeTarget,
  PersonaSummary,
  ProjectColor,
  ProjectFolderLocation,
  ProjectFolderView,
  ProjectIcon,
  ProjectView,
  ValidatePathResponse,
} from '../../api/types';
import {
  AlertTriangleIcon,
  ArchiveIcon,
  CheckCircleIcon,
  FolderIcon,
  PlusIcon,
  RefreshIcon,
  ServerNodeIcon,
  TrashIcon,
} from '../../components/Icons';
import { PasskeyModal } from '../../components/PasskeyModal';
import {
  PROJECT_COLORS,
  PROJECT_ICONS,
  ProjectGlyph,
  projectColorVar,
  sortProjectFolders,
  sortProjects,
} from '../projects/projectUtils';

const MAX_FOLDERS_PER_PROJECT = 8;
const MAX_INSTRUCTIONS_LEN = 8192;

interface ProjectsSettingsScreenProps {
  client: AuraWorkspaceClient;
  deviceId: string;
  personas: PersonaSummary[];
  nodeTargets: NodeTarget[];
  projects: ProjectView[];
  onProjectsChanged: () => Promise<void>;
  onOpenNewProject: () => void;
  onOpenPairNode?: () => void;
  onNotice?: (notice: { kind: 'success' | 'danger'; text: string }) => void;
}

interface PendingFolderPasskey {
  title: string;
  description: string;
  previewLines: string[];
  confirmLabel: string;
  execute: () => Promise<void>;
}

export function ProjectsSettingsScreen({
  client,
  deviceId,
  personas,
  nodeTargets,
  projects: initialProjects,
  onProjectsChanged,
  onOpenNewProject,
  onOpenPairNode,
  onNotice,
}: ProjectsSettingsScreenProps) {
  const [showArchived, setShowArchived] = useState(false);
  const [projects, setProjects] = useState<ProjectView[]>(initialProjects);
  const [selectedProjectId, setSelectedProjectId] = useState<string>(initialProjects[0]?.id || '');
  const [loading, setLoading] = useState(false);
  const [busy, setBusy] = useState(false);

  const [nameDraft, setNameDraft] = useState('');
  const [slugDraft, setSlugDraft] = useState('');
  const [instructionsDraft, setInstructionsDraft] = useState('');
  const [personaDraft, setPersonaDraft] = useState('');
  const [modelRouteDraft, setModelRouteDraft] = useState('');
  const [approvalModeDraft, setApprovalModeDraft] = useState<'' | 'strict' | 'auto_safe' | 'bypass'>('');
  const [sandboxModeDraft, setSandboxModeDraft] = useState<'' | 'enforce' | 'none'>('');
  const [colorDraft, setColorDraft] = useState<ProjectColor>('cobalt');
  const [iconDraft, setIconDraft] = useState<ProjectIcon>('folder');
  const [pinnedDraft, setPinnedDraft] = useState(false);

  const [aliasEdits, setAliasEdits] = useState<Record<string, string>>({});
  const [editingPathFolderId, setEditingPathFolderId] = useState<string | null>(null);
  const [editPathDraft, setEditPathDraft] = useState('');
  const [editPathValidation, setEditPathValidation] = useState<ValidatePathResponse | null>(null);

  const [addFolderHost, setAddFolderHost] = useState<ProjectFolderLocation>('station');
  const [addStationPath, setAddStationPath] = useState('');
  const [addStationAlias, setAddStationAlias] = useState('');
  const [addStationRO, setAddStationRO] = useState(false);
  const [addPathValidation, setAddPathValidation] = useState<ValidatePathResponse | null>(null);
  const [addNodeId, setAddNodeId] = useState(nodeTargets[0]?.device_id || '');

  const [confirmDeleteId, setConfirmDeleteId] = useState<string | null>(null);
  const [passkeyAction, setPasskeyAction] = useState<PendingFolderPasskey | null>(null);
  const hydratedProjectIdRef = useRef<string>('');

  const refreshProjects = useCallback(async () => {
    setLoading(true);
    try {
      const res = await client.listProjects(showArchived);
      setProjects(res.projects);
    } catch (err) {
      onNotice?.({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to load projects' });
    } finally {
      setLoading(false);
    }
  }, [client, showArchived, onNotice]);

  useEffect(() => {
    void refreshProjects();
  }, [refreshProjects]);

  useEffect(() => {
    setProjects(showArchived ? initialProjects : initialProjects.filter((p) => !p.archived));
  }, [initialProjects, showArchived]);

  const orderedProjects = useMemo(() => sortProjects(projects), [projects]);

  useEffect(() => {
    if (orderedProjects.length === 0) {
      setSelectedProjectId('');
      return;
    }
    if (!orderedProjects.some((p) => p.id === selectedProjectId)) {
      setSelectedProjectId(orderedProjects[0].id);
    }
  }, [orderedProjects, selectedProjectId]);

  const selectedProject = useMemo(
    () => orderedProjects.find((p) => p.id === selectedProjectId) || null,
    [orderedProjects, selectedProjectId],
  );

  const hydrateDraftsFromProject = useCallback((project: ProjectView) => {
    setNameDraft(project.name);
    setSlugDraft(project.slug);
    setInstructionsDraft(project.instructions || '');
    setPersonaDraft(project.default_persona_id || '');
    setModelRouteDraft(project.default_model_route || '');
    setApprovalModeDraft((project.default_approval_mode || '') as '' | 'strict' | 'auto_safe' | 'bypass');
    setSandboxModeDraft((project.default_sandbox_mode || '') as '' | 'enforce' | 'none');
    setColorDraft(project.color || 'cobalt');
    setIconDraft(project.icon || 'folder');
    setPinnedDraft(project.pinned);
    setAliasEdits({});
    setEditingPathFolderId(null);
    setEditPathDraft('');
    setEditPathValidation(null);
    setAddStationPath('');
    setAddStationAlias('');
    setAddStationRO(false);
    setAddPathValidation(null);
    setConfirmDeleteId(null);
  }, []);

  useEffect(() => {
    if (!selectedProject) {
      hydratedProjectIdRef.current = '';
      return;
    }
    if (hydratedProjectIdRef.current !== selectedProject.id) {
      hydratedProjectIdRef.current = selectedProject.id;
      hydrateDraftsFromProject(selectedProject);
    }
  }, [selectedProject, hydrateDraftsFromProject]);

  useEffect(() => {
    if (!selectedProject) return;
    if (selectedProject.host_kind === 'node') {
      setAddFolderHost('node');
      if (selectedProject.device_id) setAddNodeId(selectedProject.device_id);
    } else if (selectedProject.host_kind === 'station') {
      setAddFolderHost('station');
    }
  }, [selectedProject?.id, selectedProject?.host_kind, selectedProject?.device_id]);

  const syncAfterMutation = async (updated?: ProjectView) => {
    if (updated) {
      setProjects((prev) => {
        const exists = prev.some((p) => p.id === updated.id);
        return exists ? prev.map((p) => (p.id === updated.id ? updated : p)) : [updated, ...prev];
      });
    }
    await onProjectsChanged();
    await refreshProjects();
  };

  const handleSaveMetadata = async () => {
    if (!selectedProject || !nameDraft.trim()) return;
    setBusy(true);
    try {
      const res = await client.updateProject(selectedProject.id, {
        name: nameDraft.trim(),
        slug: slugDraft.trim() || undefined,
        instructions: instructionsDraft,
        default_persona_id: personaDraft,
        default_model_route: modelRouteDraft.trim(),
        default_approval_mode: approvalModeDraft,
        default_sandbox_mode: sandboxModeDraft,
        color: colorDraft,
        icon: iconDraft,
        pinned: pinnedDraft,
      });
      hydrateDraftsFromProject(res.project);
      await syncAfterMutation(res.project);
      onNotice?.({ kind: 'success', text: `Saved project "${res.project.name}".` });
    } catch (err) {
      onNotice?.({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to update project' });
    } finally {
      setBusy(false);
    }
  };

  const handleArchiveToggle = async () => {
    if (!selectedProject) return;
    setBusy(true);
    try {
      const nextArchived = !selectedProject.archived;
      const res = await client.archiveProject(selectedProject.id, nextArchived);
      await syncAfterMutation(res.project);
      onNotice?.({
        kind: 'success',
        text: nextArchived ? `Archived "${res.project.name}".` : `Restored "${res.project.name}".`,
      });
    } catch (err) {
      onNotice?.({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to update archive state' });
    } finally {
      setBusy(false);
    }
  };

  const handleConfirmDelete = async () => {
    if (!selectedProject) return;
    setBusy(true);
    try {
      const res = await client.deleteProject(selectedProject.id);
      setConfirmDeleteId(null);
      await syncAfterMutation();
      onNotice?.({
        kind: 'success',
        text: `Deleted project "${selectedProject.name}" and detached ${res.detached_sessions} session(s) to General.`,
      });
    } catch (err) {
      onNotice?.({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to delete project' });
    } finally {
      setBusy(false);
    }
  };

  const handleSetPrimary = async (folder: ProjectFolderView) => {
    if (!selectedProject) return;
    setBusy(true);
    try {
      const res = await client.updateProjectFolder(selectedProject.id, folder.id, { is_primary: true });
      await syncAfterMutation(res.project);
      onNotice?.({ kind: 'success', text: `Set "${folder.alias}" as primary folder.` });
    } catch (err) {
      onNotice?.({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to set primary folder' });
    } finally {
      setBusy(false);
    }
  };

  const handleRenameFolderAlias = async (folder: ProjectFolderView) => {
    if (!selectedProject) return;
    const nextAlias = (aliasEdits[folder.id] || '').trim();
    if (!nextAlias || nextAlias === folder.alias) return;
    setBusy(true);
    try {
      const res = await client.updateProjectFolder(selectedProject.id, folder.id, { alias: nextAlias });
      await syncAfterMutation(res.project);
      onNotice?.({ kind: 'success', text: `Renamed folder alias to "${nextAlias}".` });
    } catch (err) {
      onNotice?.({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to rename folder alias' });
    } finally {
      setBusy(false);
    }
  };

  const handleToggleFolderReadOnly = async (folder: ProjectFolderView) => {
    if (!selectedProject) return;
    const nextReadOnly = !folder.read_only;
    if (folder.location === 'station' && folder.read_only && !nextReadOnly) {
      setBusy(true);
      try {
        const grant = await client.requestStationGrantChallenge({
          action: 'update_folder',
          project_id: selectedProject.id,
          folder_id: folder.id,
          folders: folder.root_path ? [{ root_path: folder.root_path, read_only: false }] : undefined,
        });
        setPasskeyAction({
          title: `Enable Write Access for "${folder.alias}"`,
          description:
            'Widening a Primary Station folder from Read-Only to Read-Write requires fresh hardware verification.',
          previewLines: [
            `Project: ${selectedProject.name} (${selectedProject.slug})`,
            `Folder: ${folder.alias} (${folder.root_path || ''})`,
            'Access Change: Read-Only -> Read-Write',
            `Request Digest: sha256:${grant.request_digest.slice(0, 12)}`,
          ],
          confirmLabel: 'Verify & Enable Write Access',
          execute: async () => {
            const challenge = grant.unlock_challenge;
            const proof = await client.bridge.signUnlockChallenge({
              domain: 'operation',
              nonce: challenge.nonce,
              deviceId: challenge.device_id || deviceId,
              operationId: challenge.operation_id || 'projects.approve_station_folder',
              requestDigest: grant.request_digest,
              previewDigest: grant.preview_digest,
              webauthnOptions: challenge.webauthn_options,
            });
            const res = await client.updateProjectFolder(selectedProject.id, folder.id, {
              read_only: false,
              request_digest: grant.request_digest,
              preview_digest: grant.preview_digest,
              unlock_proof: proof,
            });
            setPasskeyAction(null);
            await syncAfterMutation(res.project);
            onNotice?.({ kind: 'success', text: `Enabled Read-Write access on "${folder.alias}".` });
          },
        });
      } catch (err) {
        onNotice?.({
          kind: 'danger',
          text: err instanceof Error ? err.message : 'Failed to request Station grant challenge',
        });
      } finally {
        setBusy(false);
      }
      return;
    }

    setBusy(true);
    try {
      const res = await client.updateProjectFolder(selectedProject.id, folder.id, { read_only: nextReadOnly });
      await syncAfterMutation(res.project);
      onNotice?.({
        kind: 'success',
        text: nextReadOnly
          ? `Tightened "${folder.alias}" to Read-Only.`
          : `Set "${folder.alias}" to Read-Write.`,
      });
    } catch (err) {
      onNotice?.({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to update folder access' });
    } finally {
      setBusy(false);
    }
  };

  const handleSaveStationPathEdit = async (folder: ProjectFolderView) => {
    if (!selectedProject || !editPathValidation?.valid || !editPathValidation.canonical_path) return;
    const canonical = editPathValidation.canonical_path;
    const validation = editPathValidation;
    setBusy(true);
    try {
      const grant = await client.requestStationGrantChallenge({
        action: 'update_folder',
        project_id: selectedProject.id,
        folder_id: folder.id,
        folders: [{ root_path: canonical, read_only: folder.read_only }],
      });
      setPasskeyAction({
        title: `Change Station Folder Path for "${folder.alias}"`,
        description: 'Updating a Primary Station folder root path requires fresh hardware verification.',
        previewLines: [
          `Project: ${selectedProject.name} (${selectedProject.slug})`,
          `Folder: ${folder.alias}`,
          `New Path: ${canonical}`,
          `Containment: ${validation.sandbox_posture || folder.sandbox_posture}`,
          `Request Digest: sha256:${grant.request_digest.slice(0, 12)}`,
        ],
        confirmLabel: 'Verify & Update Path',
        execute: async () => {
          const challenge = grant.unlock_challenge;
          const proof = await client.bridge.signUnlockChallenge({
            domain: 'operation',
            nonce: challenge.nonce,
            deviceId: challenge.device_id || deviceId,
            operationId: challenge.operation_id || 'projects.approve_station_folder',
            requestDigest: grant.request_digest,
            previewDigest: grant.preview_digest,
            webauthnOptions: challenge.webauthn_options,
          });
          const res = await client.updateProjectFolder(selectedProject.id, folder.id, {
            root_path: canonical,
            request_digest: grant.request_digest,
            preview_digest: grant.preview_digest,
            unlock_proof: proof,
          });
          setPasskeyAction(null);
          setEditingPathFolderId(null);
          setEditPathDraft('');
          setEditPathValidation(null);
          await syncAfterMutation(res.project);
          onNotice?.({ kind: 'success', text: `Updated path for "${folder.alias}".` });
        },
      });
    } catch (err) {
      onNotice?.({
        kind: 'danger',
        text: err instanceof Error ? err.message : 'Failed to request Station grant challenge',
      });
    } finally {
      setBusy(false);
    }
  };

  const handleDetachFolder = async (folder: ProjectFolderView) => {
    if (!selectedProject) return;
    setBusy(true);
    try {
      const res = await client.deleteProjectFolder(selectedProject.id, folder.id);
      await syncAfterMutation(res.project);
      onNotice?.({ kind: 'success', text: `Detached folder "${folder.alias}".` });
    } catch (err) {
      onNotice?.({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to detach folder' });
    } finally {
      setBusy(false);
    }
  };

  const validateNewStationPath = async (rawPath: string) => {
    if (!selectedProject || !rawPath.trim()) return;
    try {
      const res = await client.validateProjectPath(rawPath.trim(), selectedProject.id);
      setAddPathValidation(res);
      if (res.valid && res.suggested_alias && !addStationAlias.trim()) {
        setAddStationAlias(res.suggested_alias);
      }
    } catch (err) {
      setAddPathValidation({
        valid: false,
        is_git_repo: false,
        error_code: 'validate_failed',
        reason: err instanceof Error ? err.message : 'Path validation failed',
      });
    }
  };

  const handleBrowseNewStationFolder = async () => {
    if (!client.bridge.pickWorkspaceFolder) return;
    const picked = await client.bridge.pickWorkspaceFolder();
    if (!picked) return;
    setAddStationPath(picked);
    setAddStationAlias('');
    await validateNewStationPath(picked);
  };

  const handleAttachStationFolder = async () => {
    if (!selectedProject || !addPathValidation?.valid || !addPathValidation.canonical_path) return;
    const canonical = addPathValidation.canonical_path;
    const alias = (addStationAlias.trim() || addPathValidation.suggested_alias || 'folder').toLowerCase();
    const validation = addPathValidation;
    setBusy(true);
    try {
      const grant = await client.requestStationGrantChallenge({
        action: 'add_folder',
        project_id: selectedProject.id,
        folders: [{ root_path: canonical, read_only: addStationRO }],
      });
      setPasskeyAction({
        title: `Attach Station Folder "${alias}"`,
        description: 'Granting Primary Station filesystem access to a project requires fresh hardware verification.',
        previewLines: [
          `Project: ${selectedProject.name} (${selectedProject.slug})`,
          `Folder: ${alias} (${canonical})`,
          `Access: ${addStationRO ? 'Read-Only' : 'Read-Write'} · ${validation.sandbox_posture || 'host_os_core'}`,
          `Request Digest: sha256:${grant.request_digest.slice(0, 12)}`,
        ],
        confirmLabel: 'Verify & Attach Folder',
        execute: async () => {
          const challenge = grant.unlock_challenge;
          const proof = await client.bridge.signUnlockChallenge({
            domain: 'operation',
            nonce: challenge.nonce,
            deviceId: challenge.device_id || deviceId,
            operationId: challenge.operation_id || 'projects.approve_station_folder',
            requestDigest: grant.request_digest,
            previewDigest: grant.preview_digest,
            webauthnOptions: challenge.webauthn_options,
          });
          const res = await client.addProjectFolder(selectedProject.id, {
            alias,
            location: 'station',
            root_path: canonical,
            read_only: addStationRO,
            request_digest: grant.request_digest,
            preview_digest: grant.preview_digest,
            unlock_proof: proof,
          });
          setPasskeyAction(null);
          setAddStationPath('');
          setAddStationAlias('');
          setAddStationRO(false);
          setAddPathValidation(null);
          await syncAfterMutation(res.project);
          onNotice?.({ kind: 'success', text: `Attached Station folder "${res.folder.alias}".` });
        },
      });
    } catch (err) {
      onNotice?.({
        kind: 'danger',
        text: err instanceof Error ? err.message : 'Failed to request Station grant challenge',
      });
    } finally {
      setBusy(false);
    }
  };

  const handleAttachNodeFolder = async (node: NodeTarget, workspaceAlias: string, readOnly: boolean) => {
    if (!selectedProject) return;
    setBusy(true);
    try {
      const res = await client.addProjectFolder(selectedProject.id, {
        alias: workspaceAlias,
        location: 'node',
        device_id: node.device_id,
        workspace_alias: workspaceAlias,
        read_only: readOnly,
      });
      await syncAfterMutation(res.project);
      onNotice?.({ kind: 'success', text: `Attached Remote Node folder "${res.folder.alias}".` });
    } catch (err) {
      onNotice?.({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to attach remote folder' });
    } finally {
      setBusy(false);
    }
  };

  const selectedFolders = selectedProject ? sortProjectFolders(selectedProject.folders) : [];
  const hostLocked = selectedProject && selectedFolders.length > 0 ? selectedProject.host_kind : 'none';
  const effectiveAddHost: ProjectFolderLocation =
    hostLocked === 'station' ? 'station' : hostLocked === 'node' ? 'node' : addFolderHost;
  const effectiveAddNodeId =
    hostLocked === 'node' && selectedProject?.device_id ? selectedProject.device_id : addNodeId;
  const selectedAddNode = nodeTargets.find((n) => n.device_id === effectiveAddNodeId);

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 16 }} data-testid="settings-projects-screen">
      <div className="card">
        <div className="card-header">
          <div>
            <h2 className="card-title">Projects &amp; Workspace Folders</h2>
            <p className="card-subtitle">
              Manage coding and non-coding projects, standing instructions, defaults, and multi-root folders across
              Primary Station and paired Remote Nodes.
            </p>
          </div>
          <div className="row-actions">
            <label className="row-actions" style={{ gap: 6, cursor: 'pointer', fontSize: 13 }}>
              <input
                type="checkbox"
                checked={showArchived}
                onChange={(e) => setShowArchived(e.target.checked)}
              />
              <span>Show Archived</span>
            </label>
            <button type="button" className="btn btn-sm" onClick={() => void refreshProjects()} disabled={loading}>
              <RefreshIcon size={14} />
              <span>Refresh</span>
            </button>
            <button
              type="button"
              className="btn btn-primary btn-sm"
              data-testid="settings-new-project-btn"
              onClick={onOpenNewProject}
            >
              <PlusIcon size={14} />
              <span>+ New Project</span>
            </button>
          </div>
        </div>

        {orderedProjects.length === 0 ? (
          <p className="card-subtitle">
            {loading
              ? 'Loading projects...'
              : 'No projects yet. Create a project for coding repositories or non-coding initiatives.'}
          </p>
        ) : (
          <div className="grid-2" style={{ gridTemplateColumns: 'minmax(220px, 280px) minmax(0, 1fr)' }}>
            <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }} data-testid="settings-projects-list">
              {orderedProjects.map((p) => (
                <button
                  key={p.id}
                  type="button"
                  className={`target-picker-item ${p.id === selectedProjectId ? 'selected' : ''}`}
                  data-testid={`settings-project-item-${p.id}`}
                  onClick={() => setSelectedProjectId(p.id)}
                >
                  <span className="row-actions" style={{ gap: 7, minWidth: 0 }}>
                    <ProjectGlyph icon={p.icon} color={p.color} size={15} />
                    <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                      {p.name}
                    </span>
                  </span>
                  <span className="row-actions" style={{ gap: 4 }}>
                    {p.archived && <span className="badge badge-warn">Archived</span>}
                    <span className="badge mono">{p.folders.length}</span>
                  </span>
                </button>
              ))}
            </div>

            {selectedProject && (
              <div style={{ display: 'flex', flexDirection: 'column', gap: 16 }} data-testid="settings-project-editor">
                <div className="card card-compact">
                  <div className="card-header">
                    <div className="row-actions">
                      <ProjectGlyph icon={selectedProject.icon} color={selectedProject.color} size={17} />
                      <strong>{selectedProject.name}</strong>
                      <code className="mono field-hint">{selectedProject.slug}</code>
                      {selectedProject.archived && <span className="badge badge-warn">Archived</span>}
                    </div>
                    <span className="badge mono">{selectedProject.session_count} sessions</span>
                  </div>

                  <div className="grid-2">
                    <div className="field">
                      <label className="field-label" htmlFor="edit-project-name">
                        Name
                      </label>
                      <input
                        id="edit-project-name"
                        className="input input-sm"
                        value={nameDraft}
                        onChange={(e) => setNameDraft(e.target.value)}
                      />
                    </div>
                    <div className="field">
                      <label className="field-label" htmlFor="edit-project-slug">
                        Slug
                      </label>
                      <input
                        id="edit-project-slug"
                        className="input input-sm mono"
                        value={slugDraft}
                        onChange={(e) => setSlugDraft(e.target.value)}
                      />
                    </div>
                  </div>

                  <div className="field">
                    <label className="field-label" htmlFor="edit-project-instructions">
                      <span>Project Instructions</span>
                      <span className="field-hint mono">
                        {instructionsDraft.length}/{MAX_INSTRUCTIONS_LEN}
                      </span>
                    </label>
                    <textarea
                      id="edit-project-instructions"
                      className="textarea"
                      rows={3}
                      maxLength={MAX_INSTRUCTIONS_LEN}
                      value={instructionsDraft}
                      onChange={(e) => setInstructionsDraft(e.target.value)}
                    />
                  </div>

                  <div className="grid-2">
                    <div className="field">
                      <label className="field-label" htmlFor="edit-project-persona">
                        Default Persona
                      </label>
                      <select
                        id="edit-project-persona"
                        className="select select-sm"
                        value={personaDraft}
                        onChange={(e) => setPersonaDraft(e.target.value)}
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
                      <label className="field-label" htmlFor="edit-project-model-route">
                        Default Model Route
                      </label>
                      <input
                        id="edit-project-model-route"
                        className="input input-sm mono"
                        value={modelRouteDraft}
                        onChange={(e) => setModelRouteDraft(e.target.value)}
                      />
                    </div>
                  </div>

                  <div className="grid-2">
                    <div className="field">
                      <label className="field-label" htmlFor="edit-project-approval-mode">
                        Default Approval Mode
                      </label>
                      <select
                        id="edit-project-approval-mode"
                        className="select select-sm"
                        value={approvalModeDraft}
                        onChange={(e) =>
                          setApprovalModeDraft(e.target.value as '' | 'strict' | 'auto_safe' | 'bypass')
                        }
                      >
                        <option value="">Inherit Global</option>
                        <option value="strict">Strict</option>
                        <option value="auto_safe">Auto Safe</option>
                        <option value="bypass">Bypass</option>
                      </select>
                    </div>
                    <div className="field">
                      <label className="field-label" htmlFor="edit-project-sandbox-mode">
                        Default Sandbox Mode
                      </label>
                      <select
                        id="edit-project-sandbox-mode"
                        className="select select-sm"
                        value={sandboxModeDraft}
                        onChange={(e) => setSandboxModeDraft(e.target.value as '' | 'enforce' | 'none')}
                      >
                        <option value="">Inherit Global</option>
                        <option value="enforce">Enforce</option>
                        <option value="none">None (Admin)</option>
                      </select>
                    </div>
                  </div>

                  <div className="grid-2">
                    <div className="field">
                      <span className="field-label">Color</span>
                      <div className="color-swatch-row">
                        {PROJECT_COLORS.map((c) => (
                          <button
                            key={c.id}
                            type="button"
                            className={`color-swatch-btn ${colorDraft === c.id ? 'selected' : ''}`}
                            onClick={() => setColorDraft(c.id)}
                          >
                            <span className="color-dot" style={{ background: projectColorVar(c.id) }} />
                            <span>{c.label}</span>
                          </button>
                        ))}
                      </div>
                    </div>
                    <div className="field">
                      <span className="field-label">Icon</span>
                      <div className="color-swatch-row">
                        {PROJECT_ICONS.map((ic) => (
                          <button
                            key={ic.id}
                            type="button"
                            className={`color-swatch-btn ${iconDraft === ic.id ? 'selected' : ''}`}
                            onClick={() => setIconDraft(ic.id)}
                          >
                            <ProjectGlyph icon={ic.id} color={colorDraft} size={14} />
                            <span>{ic.label}</span>
                          </button>
                        ))}
                      </div>
                    </div>
                  </div>

                  <div className="row-actions" style={{ justifyContent: 'space-between' }}>
                    <label className="row-actions" style={{ cursor: 'pointer', fontSize: 13 }}>
                      <input
                        type="checkbox"
                        checked={pinnedDraft}
                        onChange={(e) => setPinnedDraft(e.target.checked)}
                      />
                      <span>Pinned in sidebar</span>
                    </label>
                    <button
                      type="button"
                      className="btn btn-primary btn-sm"
                      data-testid="save-project-meta-btn"
                      disabled={busy || !nameDraft.trim()}
                      onClick={() => void handleSaveMetadata()}
                    >
                      Save Project
                    </button>
                  </div>
                </div>

                <div className="card card-compact" data-testid="project-folders-editor">
                  <div className="card-header">
                    <div>
                      <strong style={{ fontSize: 14 }}>
                        Attached Folders ({selectedFolders.length}/{MAX_FOLDERS_PER_PROJECT})
                      </strong>
                      <p className="field-hint" style={{ margin: '2px 0 0' }}>
                        All folders attached to one project run on the same host with independent RW/RO isolation.
                      </p>
                    </div>
                    {selectedProject.host_kind !== 'none' && (
                      <span className="badge badge-node mono">
                        {selectedProject.host_kind === 'station'
                          ? 'Primary Station'
                          : selectedProject.device_name || selectedProject.device_id}
                      </span>
                    )}
                  </div>

                  {selectedFolders.length === 0 ? (
                    <p className="card-subtitle">
                      No folders attached — this is a non-coding project (filesystem tools remain disabled).
                    </p>
                  ) : (
                    <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
                      {selectedFolders.map((folder) => {
                        const aliasDraft = aliasEdits[folder.id] ?? folder.alias;
                        return (
                          <div
                            key={folder.id}
                            className="card card-compact"
                            style={{ gap: 8, background: 'var(--bg-subtle)' }}
                            data-testid={`project-folder-row-${folder.id}`}
                          >
                            <div className="row-actions" style={{ justifyContent: 'space-between' }}>
                              <div className="row-actions" style={{ gap: 6 }}>
                                <FolderIcon size={14} />
                                <input
                                  className="input input-sm mono"
                                  aria-label={`Alias for ${folder.alias}`}
                                  value={aliasDraft}
                                  onChange={(e) =>
                                    setAliasEdits((prev) => ({ ...prev, [folder.id]: e.target.value }))
                                  }
                                  style={{ width: 130 }}
                                />
                                {aliasDraft.trim() !== folder.alias && (
                                  <button
                                    type="button"
                                    className="btn btn-sm"
                                    disabled={busy}
                                    onClick={() => void handleRenameFolderAlias(folder)}
                                  >
                                    Save Alias
                                  </button>
                                )}
                                {folder.is_primary && <span className="badge badge-accent">Primary</span>}
                                <span className={`badge mono ${folder.read_only ? '' : 'badge-success'}`}>
                                  {folder.read_only ? 'RO' : 'RW'}
                                </span>
                                <span className="badge mono">{folder.sandbox_posture}</span>
                              </div>

                              <div className="row-actions" style={{ gap: 6 }}>
                                {!folder.is_primary && (
                                  <button
                                    type="button"
                                    className="btn btn-sm"
                                    data-testid={`set-primary-folder-${folder.id}`}
                                    disabled={busy}
                                    onClick={() => void handleSetPrimary(folder)}
                                  >
                                    Set Primary
                                  </button>
                                )}
                                <button
                                  type="button"
                                  className="btn btn-sm"
                                  data-testid={`toggle-ro-folder-${folder.id}`}
                                  disabled={busy}
                                  onClick={() => void handleToggleFolderReadOnly(folder)}
                                >
                                  {folder.read_only ? 'Enable Write (RW)' : 'Set Read-Only (RO)'}
                                </button>
                                {folder.location === 'station' && (
                                  <button
                                    type="button"
                                    className="btn btn-sm"
                                    onClick={() => {
                                      setEditingPathFolderId(editingPathFolderId === folder.id ? null : folder.id);
                                      setEditPathDraft(folder.root_path || '');
                                      setEditPathValidation(null);
                                    }}
                                  >
                                    Change Path
                                  </button>
                                )}
                                <button
                                  type="button"
                                  className="btn btn-danger btn-sm"
                                  data-testid={`detach-folder-${folder.id}`}
                                  disabled={busy}
                                  onClick={() => void handleDetachFolder(folder)}
                                >
                                  <TrashIcon size={13} />
                                  <span>Detach</span>
                                </button>
                              </div>
                            </div>

                            <div className="mono field-hint">
                              {folder.location === 'station'
                                ? folder.root_path
                                : `${folder.device_id} · ${folder.workspace_alias}`}
                            </div>

                            {editingPathFolderId === folder.id && (
                              <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
                                <div className="row-actions">
                                  <input
                                    className="input input-sm mono"
                                    aria-label={`New Station path for ${folder.alias}`}
                                    value={editPathDraft}
                                    onChange={(e) => {
                                      setEditPathDraft(e.target.value);
                                      setEditPathValidation(null);
                                    }}
                                    style={{ flex: 1 }}
                                  />
                                  <button
                                    type="button"
                                    className="btn btn-sm"
                                    onClick={() => {
                                      if (!editPathDraft.trim()) return;
                                      void client
                                        .validateProjectPath(editPathDraft.trim(), selectedProject.id)
                                        .then(setEditPathValidation)
                                        .catch((err) =>
                                          setEditPathValidation({
                                            valid: false,
                                            is_git_repo: false,
                                            reason: err instanceof Error ? err.message : 'Validation failed',
                                          }),
                                        );
                                    }}
                                  >
                                    Validate
                                  </button>
                                  {editPathValidation?.valid && (
                                    <button
                                      type="button"
                                      className="btn btn-primary btn-sm"
                                      disabled={busy}
                                      onClick={() => void handleSaveStationPathEdit(folder)}
                                    >
                                      Verify &amp; Save Path
                                    </button>
                                  )}
                                </div>
                                {editPathValidation && !editPathValidation.valid && (
                                  <span className="field-hint" style={{ color: 'var(--danger-ink)' }}>
                                    {editPathValidation.reason || editPathValidation.error_code}
                                  </span>
                                )}
                              </div>
                            )}
                          </div>
                        );
                      })}
                    </div>
                  )}

                  {selectedFolders.length < MAX_FOLDERS_PER_PROJECT && (
                    <div
                      style={{
                        display: 'flex',
                        flexDirection: 'column',
                        gap: 8,
                        paddingTop: 8,
                        borderTop: '1px solid var(--border-subtle)',
                      }}
                      data-testid="add-project-folder-panel"
                    >
                      <div className="row-actions" style={{ justifyContent: 'space-between' }}>
                        <strong style={{ fontSize: 13 }}>Add Folder</strong>
                        {hostLocked === 'none' && (
                          <div className="segmented" role="group" aria-label="Add folder host">
                            <button
                              type="button"
                              className="segmented-btn"
                              aria-pressed={effectiveAddHost === 'station'}
                              onClick={() => setAddFolderHost('station')}
                            >
                              Primary Station
                            </button>
                            <button
                              type="button"
                              className="segmented-btn"
                              aria-pressed={effectiveAddHost === 'node'}
                              onClick={() => setAddFolderHost('node')}
                            >
                              Remote Node
                            </button>
                          </div>
                        )}
                      </div>

                      {effectiveAddHost === 'station' ? (
                        <>
                          <div className="row-actions">
                            {client.bridge.pickWorkspaceFolder && (
                              <button
                                type="button"
                                className="btn btn-sm"
                                onClick={() => void handleBrowseNewStationFolder()}
                              >
                                Browse Folder…
                              </button>
                            )}
                            <input
                              className="input input-sm mono"
                              aria-label="Add Station folder path"
                              placeholder="/srv/repos/docs"
                              value={addStationPath}
                              onChange={(e) => {
                                setAddStationPath(e.target.value);
                                setAddPathValidation(null);
                              }}
                              style={{ flex: 1 }}
                            />
                            <button
                              type="button"
                              className="btn btn-sm"
                              disabled={!addStationPath.trim()}
                              onClick={() => void validateNewStationPath(addStationPath)}
                            >
                              Validate Path
                            </button>
                          </div>
                          {addPathValidation && (
                            <div
                              className={`banner ${addPathValidation.valid ? 'banner-success' : 'banner-danger'}`}
                            >
                              {addPathValidation.valid ? (
                                <div className="row-actions" style={{ gap: 6 }}>
                                  <CheckCircleIcon size={14} />
                                  <code className="mono">{addPathValidation.canonical_path}</code>
                                </div>
                              ) : (
                                <div className="row-actions" style={{ gap: 6 }}>
                                  <AlertTriangleIcon size={14} />
                                  <span>{addPathValidation.reason || addPathValidation.error_code}</span>
                                </div>
                              )}
                            </div>
                          )}
                          {addPathValidation?.valid && (
                            <div className="row-actions">
                              <input
                                className="input input-sm mono"
                                aria-label="New folder alias"
                                placeholder="alias"
                                value={addStationAlias}
                                onChange={(e) => setAddStationAlias(e.target.value)}
                                style={{ maxWidth: 160 }}
                              />
                              <label className="row-actions" style={{ gap: 4, fontSize: 12.5 }}>
                                <input
                                  type="checkbox"
                                  checked={addStationRO}
                                  onChange={(e) => setAddStationRO(e.target.checked)}
                                />
                                <span>Read-Only</span>
                              </label>
                              <button
                                type="button"
                                className="btn btn-primary btn-sm"
                                data-testid="confirm-add-station-folder-btn"
                                disabled={busy}
                                onClick={() => void handleAttachStationFolder()}
                              >
                                Verify &amp; Attach Folder
                              </button>
                            </div>
                          )}
                        </>
                      ) : (
                        <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
                          {nodeTargets.length === 0 ? (
                            <div className="row-actions">
                              <span className="field-hint">No paired Remote Nodes available.</span>
                              {onOpenPairNode && (
                                <button type="button" className="btn btn-sm" onClick={onOpenPairNode}>
                                  + Pair Node
                                </button>
                              )}
                            </div>
                          ) : (
                            <>
                              <select
                                className="select select-sm"
                                aria-label="Select Remote Node"
                                value={effectiveAddNodeId}
                                disabled={hostLocked === 'node'}
                                onChange={(e) => setAddNodeId(e.target.value)}
                              >
                                {nodeTargets.map((n) => (
                                  <option key={n.device_id} value={n.device_id}>
                                    {n.name}
                                  </option>
                                ))}
                              </select>
                              {(selectedAddNode?.workspaces || [])
                                .filter((w) => w.owner_enabled)
                                .map((ws) => {
                                  const alreadyAttached = selectedFolders.some(
                                    (f) => f.workspace_alias === ws.workspace_alias,
                                  );
                                  return (
                                    <div
                                      key={ws.workspace_alias}
                                      className="row-actions"
                                      style={{ justifyContent: 'space-between' }}
                                    >
                                      <span className="row-actions mono" style={{ fontSize: 12.5 }}>
                                        <ServerNodeIcon size={13} />
                                        <strong>{ws.workspace_alias}</strong>
                                        <span className="field-hint">{ws.root_path}</span>
                                      </span>
                                      <button
                                        type="button"
                                        className="btn btn-sm"
                                        disabled={busy || alreadyAttached}
                                        onClick={() =>
                                          selectedAddNode &&
                                          void handleAttachNodeFolder(selectedAddNode, ws.workspace_alias, ws.read_only)
                                        }
                                      >
                                        {alreadyAttached ? 'Attached' : 'Attach'}
                                      </button>
                                    </div>
                                  );
                                })}
                            </>
                          )}
                        </div>
                      )}
                    </div>
                  )}
                </div>

                <div className="card card-compact" style={{ borderColor: 'var(--border-strong)' }}>
                  <div className="row-actions" style={{ justifyContent: 'space-between' }}>
                    <button
                      type="button"
                      className="btn btn-sm"
                      data-testid="archive-project-btn"
                      disabled={busy}
                      onClick={() => void handleArchiveToggle()}
                    >
                      <ArchiveIcon size={14} />
                      <span>{selectedProject.archived ? 'Unarchive Project' : 'Archive Project'}</span>
                    </button>

                    <button
                      type="button"
                      className="btn btn-danger btn-sm"
                      data-testid="delete-project-btn"
                      disabled={busy}
                      onClick={() => setConfirmDeleteId(selectedProject.id)}
                    >
                      <TrashIcon size={14} />
                      <span>Delete Project</span>
                    </button>
                  </div>

                  {confirmDeleteId === selectedProject.id && (
                    <div className="banner banner-danger" role="alert" data-testid="delete-project-confirm">
                      <div className="row-actions" style={{ gap: 8 }}>
                        <AlertTriangleIcon size={16} />
                        <span>
                          Deleting <strong>{selectedProject.name}</strong> will detach its{' '}
                          <strong>{selectedProject.session_count}</strong> linked session(s) to{' '}
                          <strong>General</strong> — zero chat history will be lost.
                        </span>
                      </div>
                      <div className="row-actions">
                        <button
                          type="button"
                          className="btn btn-sm"
                          onClick={() => setConfirmDeleteId(null)}
                        >
                          Cancel
                        </button>
                        <button
                          type="button"
                          className="btn btn-danger btn-sm"
                          data-testid="confirm-delete-project-btn"
                          disabled={busy}
                          onClick={() => void handleConfirmDelete()}
                        >
                          Confirm Delete
                        </button>
                      </div>
                    </div>
                  )}
                </div>
              </div>
            )}
          </div>
        )}
      </div>

      <PasskeyModal
        open={passkeyAction !== null}
        title={passkeyAction?.title || ''}
        description={passkeyAction?.description || ''}
        domainLabel="aura-operation-unlock-v1"
        previewLines={passkeyAction?.previewLines}
        confirmLabel={passkeyAction?.confirmLabel}
        onConfirm={async () => {
          if (passkeyAction) await passkeyAction.execute();
        }}
        onCancel={() => setPasskeyAction(null)}
      />
    </div>
  );
}
