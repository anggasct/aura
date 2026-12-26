import { useEffect, useMemo, useRef, useState } from 'react';
import type {
  AskAboutContext,
  AttachmentUploadResponse,
  CommandCatalogResponse,
  DeliveryMode,
  NodeTarget,
  ProjectView,
  SendMessageAbout,
} from '../../api/types';
import {
  AlertTriangleIcon,
  HistoryIcon,
  MessageSquareIcon,
  MicIcon,
  PaperclipIcon,
  PlusIcon,
  SendIcon,
  SlidersIcon,
  StopCircleIcon,
  XIcon,
} from '../../components/Icons';
import {
  ProjectGlyph,
  formatProjectHostBadge,
  getProjectAvailability,
  sortProjects,
} from '../projects/projectUtils';
import {
  clearEncryptedDraft,
  loadEncryptedDraft,
  saveEncryptedDraft,
} from '../auth/draftStorage';

export type ReasoningEffortHint = '' | 'off' | 'low' | 'medium' | 'high' | 'max';

export const CANONICAL_REASONING_EFFORTS: ReadonlyArray<{ id: ReasoningEffortHint; label: string }> = [
  { id: '', label: 'Auto' },
  { id: 'off', label: 'Off' },
  { id: 'low', label: 'Low' },
  { id: 'medium', label: 'Medium' },
  { id: 'high', label: 'High' },
  { id: 'max', label: 'Max' },
];

export interface ComposerSkillOption {
  name: string;
  description?: string;
}

export interface ComposerSubmitPayload {
  text: string;
  tierHint: '' | 'fast' | 'deep';
  effortHint: ReasoningEffortHint;
  skill: string;
  attachmentIds: string[];
  attachments?: AttachmentUploadResponse[];
  projectId: string | null;
  about?: SendMessageAbout;
}

interface ComposerProps {
  sessionId: string;
  turnActive: boolean;
  deliveryMode: DeliveryMode;
  deliveryModeOverride?: string;
  catalog: CommandCatalogResponse;
  availableSkills?: ComposerSkillOption[];
  projects: ProjectView[];
  activeProject: ProjectView | null;
  nodeTargets: NodeTarget[];
  onChangeProject: (projectId: string | null) => Promise<void> | void;
  onOpenNewProject: () => void;
  onCheckNode: (deviceId: string) => void;
  onChangeDeliveryMode: (mode: DeliveryMode | 'default') => Promise<void>;
  sessionApprovalMode?: string;
  sessionApprovalSource?: string;
  sessionApprovalOverride?: string;
  sessionSandboxMode?: string;
  sessionSandboxSource?: string;
  sessionSandboxOverride?: string;
  sessionSandboxExpiresAt?: string;
  onChangeSessionSecurity?: (patch: {
    approval_mode?: string | null;
    sandbox_mode?: string | null;
    sandbox_ttl?: string;
  }) => Promise<void> | void;
  onUploadAttachment: (file: File) => Promise<AttachmentUploadResponse>;
  onSubmit: (payload: ComposerSubmitPayload) => Promise<void>;
  onCancelTurn: () => Promise<void>;
  onOpenRewind: () => void;
  onToggleTalk: () => void;
  draftInjection?: { id: number; text: string } | null;
  askAbout?: AskAboutContext | null;
  onClearAskAbout?: () => void;
  draftOwnerId?: string;
  draftStay?: boolean;
  draftKeyReady?: boolean;
}

const DELIVERY_MODE_HELP: Record<DeliveryMode, string> = {
  steer: 'Guides Aura while it is still working on the current reply.',
  queue: 'Waits until the current reply finishes, then sends your follow-up.',
  interrupt: 'Stops the current reply right away and answers this instead.',
};

export function Composer({
  sessionId,
  turnActive,
  deliveryMode,
  deliveryModeOverride,
  catalog,
  availableSkills = [],
  projects,
  activeProject,
  nodeTargets,
  onChangeProject,
  onOpenNewProject,
  onCheckNode,
  onChangeDeliveryMode,
  sessionApprovalMode,
  sessionApprovalSource,
  sessionApprovalOverride,
  sessionSandboxMode,
  sessionSandboxSource,
  sessionSandboxOverride,
  sessionSandboxExpiresAt,
  onChangeSessionSecurity,
  onUploadAttachment,
  onSubmit,
  onCancelTurn,
  onOpenRewind,
  onToggleTalk,
  draftInjection,
  askAbout,
  onClearAskAbout,
  draftOwnerId,
  draftStay = false,
  draftKeyReady = false,
}: ComposerProps) {
  const [text, setText] = useState('');
  const [tierHint, setTierHint] = useState<'' | 'fast' | 'deep'>('');
  const [effortHint, setEffortHint] = useState<ReasoningEffortHint>('');
  const [skill, setSkill] = useState('');
  const [skillQuery, setSkillQuery] = useState('');
  const [attachments, setAttachments] = useState<AttachmentUploadResponse[]>([]);
  const [tuneOpen, setTuneOpen] = useState(false);
  const [uploading, setUploading] = useState(false);
  const [sending, setSending] = useState(false);
  const [slashIndex, setSlashIndex] = useState(0);
  const [error, setError] = useState<string | null>(null);
  const fileInputRef = useRef<HTMLInputElement | null>(null);
  const textareaRef = useRef<HTMLTextAreaElement | null>(null);
  const userTypedRef = useRef(false);
  const saveChainRef = useRef<Promise<void>>(Promise.resolve());

  useEffect(() => {
    setAttachments([]);
    setError(null);
    userTypedRef.current = false;
  }, [sessionId]);

  useEffect(() => {
    if (!draftOwnerId || !draftKeyReady || !sessionId) {
      return;
    }
    let cancelled = false;
    void loadEncryptedDraft({ ownerId: draftOwnerId, chatSessionId: sessionId }).then((restored) => {
      if (cancelled || restored === null || userTypedRef.current) {
        return;
      }
      setText((prev) => (prev.trim() === '' ? restored : prev));
    });
    return () => {
      cancelled = true;
    };
  }, [draftKeyReady, draftOwnerId, sessionId]);

  const persistDraftText = (nextText: string) => {
    if (!sessionId) {
      return;
    }
    const sid = sessionId;
    if (!nextText.trim()) {
      clearEncryptedDraft(sid);
      saveChainRef.current = saveChainRef.current
        .then(() => {
          clearEncryptedDraft(sid);
        })
        .catch(() => undefined);
      return;
    }
    if (!draftOwnerId || !draftKeyReady) {
      return;
    }
    const ownerId = draftOwnerId;
    const stay = draftStay;
    saveChainRef.current = saveChainRef.current
      .then(() =>
        saveEncryptedDraft({
          ownerId,
          chatSessionId: sid,
          text: nextText,
          stay,
        }).then(() => undefined),
      )
      .catch(() => undefined);
  };

  useEffect(() => {
    if (!draftOwnerId || !draftKeyReady || !sessionId || !userTypedRef.current || !text.trim()) {
      return;
    }
    const ownerId = draftOwnerId;
    const stay = draftStay;
    const sid = sessionId;
    const currentText = text;
    saveChainRef.current = saveChainRef.current
      .then(() =>
        saveEncryptedDraft({
          ownerId,
          chatSessionId: sid,
          text: currentText,
          stay,
        }).then(() => undefined),
      )
      .catch(() => undefined);
  }, [draftKeyReady, draftOwnerId, draftStay, sessionId]);

  useEffect(() => {
    if (!draftInjection) return;
    userTypedRef.current = true;
    setText(draftInjection.text);
    persistDraftText(draftInjection.text);
    const el = textareaRef.current;
    if (el) {
      el.focus();
      const len = draftInjection.text.length;
      if (typeof el.setSelectionRange === 'function') {
        requestAnimationFrame(() => el.setSelectionRange(len, len));
      }
    }
  }, [draftInjection]);

  const activeProjects = useMemo(
    () => sortProjects(projects.filter((p) => !p.archived)),
    [projects],
  );

  const projectAvailability = useMemo(
    () => getProjectAvailability(activeProject, nodeTargets),
    [activeProject, nodeTargets],
  );

  const projectBlocked = projectAvailability.blocked;

  const slashSuggestions = useMemo(() => {
    if (askAbout || !text.startsWith('/') || text.includes('\n')) return [];
    const query = text.slice(1).toLowerCase();
    const items: Array<{ command: string; usage?: string; summary: string }> = [];
    for (const c of catalog.commands || []) {
      items.push({ command: `/${c.name}`, usage: c.usage, summary: c.summary });
    }
    for (const g of catalog.groups || []) {
      for (const op of g.operations || []) {
        items.push({
          command: `/${g.name} ${op.name}`,
          usage: op.usage,
          summary: op.summary,
        });
      }
      if (!g.operations || g.operations.length === 0) {
        items.push({ command: `/${g.name}`, summary: g.summary || 'Operations group' });
      }
    }
    return items
      .filter((item) => item.command.slice(1).toLowerCase().includes(query) || item.summary.toLowerCase().includes(query))
      .slice(0, 8);
  }, [text, catalog]);

  const hasOverrides = Boolean(tierHint || effortHint || skill.trim() || attachments.length > 0);

  const handleFileChange = async (e: React.ChangeEvent<HTMLInputElement>) => {
    const file = e.target.files?.[0];
    e.target.value = '';
    if (!file) return;
    setError(null);
    setUploading(true);
    try {
      const uploaded = await onUploadAttachment(file);
      setAttachments((prev) => [...prev, uploaded]);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Attachment upload failed');
    } finally {
      setUploading(false);
    }
  };

  const handleChangeSessionSecurity = async (patch: {
    approval_mode?: string | null;
    sandbox_mode?: string | null;
    sandbox_ttl?: string;
  }) => {
    if (!onChangeSessionSecurity) return;
    setError(null);
    try {
      await onChangeSessionSecurity(patch);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to update chat security settings');
    }
  };

  const handleSend = async () => {
    if (projectBlocked) return;
    if (askAbout) {
      if (!text.trim() || sending) return;
    } else if ((!text.trim() && attachments.length === 0) || sending) {
      return;
    }
    setError(null);
    setSending(true);
    const payload: ComposerSubmitPayload = {
      text: text.trim(),
      tierHint,
      effortHint,
      skill: skill.trim(),
      attachmentIds: attachments.map((a) => a.primary_artifact_id),
      attachments: attachments.length > 0 ? [...attachments] : undefined,
      projectId: activeProject?.id || null,
      about: askAbout?.about,
    };
    try {
      await onSubmit(payload);
      const sid = sessionId;
      clearEncryptedDraft(sid);
      saveChainRef.current = saveChainRef.current
        .then(() => {
          clearEncryptedDraft(sid);
        })
        .catch(() => undefined);
      userTypedRef.current = false;
      setText('');
      setAttachments([]);
      setTuneOpen(false);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to send message');
    } finally {
      setSending(false);
    }
  };

  const handleKeyDown = (e: React.KeyboardEvent<HTMLTextAreaElement>) => {
    if (slashSuggestions.length > 0) {
      if (e.key === 'ArrowDown') {
        e.preventDefault();
        setSlashIndex((i) => (i + 1) % slashSuggestions.length);
        return;
      }
      if (e.key === 'ArrowUp') {
        e.preventDefault();
        setSlashIndex((i) => (i - 1 + slashSuggestions.length) % slashSuggestions.length);
        return;
      }
      if (e.key === 'Tab') {
        e.preventDefault();
        const picked = slashSuggestions[slashIndex] || slashSuggestions[0];
        if (picked) setText(`${picked.command} `);
        return;
      }
    }
    if (e.key === 'Enter' && !e.shiftKey) {
      e.preventDefault();
      void handleSend();
    }
  };

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 6, position: 'relative' }}>
      {error && (
        <div className="banner banner-danger" role="alert">
          <span>{error}</span>
          <button type="button" className="btn btn-ghost btn-sm" onClick={() => setError(null)}>
            Dismiss
          </button>
        </div>
      )}

      {projectBlocked && activeProject && (
        <div
          className={`banner ${projectAvailability.reason === 'halted' || projectAvailability.reason === 'drift' ? 'banner-danger' : ''}`}
          role="alert"
          data-testid="project-unavailable-banner"
        >
          <div className="row-actions">
            <AlertTriangleIcon size={16} />
            <span>
              <strong>{activeProject.name}</strong> is{' '}
              {projectAvailability.reason === 'archived'
                ? 'archived'
                : projectAvailability.reason === 'halted'
                  ? 'panic-halted'
                  : projectAvailability.reason === 'drift'
                    ? 'experiencing manifest drift'
                    : 'offline'}
              . Execution is blocked fail-closed with no fallback.
            </span>
          </div>
          <div className="row-actions">
            <button
              type="button"
              className="btn btn-primary btn-sm"
              onClick={() => void onChangeProject(null)}
            >
              Switch to General
            </button>
            {activeProject.host_kind === 'node' && activeProject.device_id && (
              <button
                type="button"
                className="btn btn-sm"
                onClick={() => onCheckNode(activeProject.device_id!)}
              >
                Check Node
              </button>
            )}
          </div>
        </div>
      )}

      {slashSuggestions.length > 0 && (
        <div className="slash-popover" role="listbox" aria-label="Slash command suggestions" data-testid="slash-autocomplete">
          {slashSuggestions.map((item, idx) => (
            <button
              key={item.command}
              type="button"
              role="option"
              aria-selected={idx === slashIndex}
              className={`slash-item ${idx === slashIndex ? 'selected' : ''}`}
              onClick={() => setText(`${item.command} `)}
            >
              <span className="mono" style={{ fontWeight: 600, fontSize: 13 }}>
                {item.command}
              </span>
              <span className="field-hint">{item.summary}</span>
            </button>
          ))}
        </div>
      )}

      {tuneOpen && (
        <div className="tune-popover" role="dialog" aria-label="Tune" data-testid="tune-popover">
          <div className="card-header">
            <strong style={{ fontSize: 13.5 }}>Tune</strong>
            <button
              type="button"
              className="btn btn-ghost btn-icon"
              aria-label="Close Tune"
              onClick={() => setTuneOpen(false)}
            >
              <XIcon size={15} />
            </button>
          </div>

          <div className="field" data-testid="tune-project-picker">
            <div className="row-actions" style={{ justifyContent: 'space-between' }}>
              <span className="field-label">Project</span>
              <button
                type="button"
                className="btn btn-ghost btn-sm"
                style={{ minHeight: 24, padding: '0 6px' }}
                onClick={() => {
                  setTuneOpen(false);
                  onOpenNewProject();
                }}
              >
                <PlusIcon size={12} />
                <span>New Project</span>
              </button>
            </div>
            <div className="target-picker-list" role="radiogroup" aria-label="Project">
              <button
                type="button"
                role="radio"
                aria-checked={activeProject === null}
                className={`target-picker-item ${activeProject === null ? 'selected' : ''}`}
                data-testid="project-option-general"
                onClick={() => void onChangeProject(null)}
              >
                <span className="row-actions" style={{ gap: 6 }}>
                  <MessageSquareIcon size={14} />
                  <span>General</span>
                </span>
                <span className="badge mono">No Folder</span>
              </button>

              {activeProjects.map((project) => {
                const isSelected = activeProject?.id === project.id;
                const avail = getProjectAvailability(project, nodeTargets);
                const hostBadge = formatProjectHostBadge(project);
                return (
                  <button
                    key={project.id}
                    type="button"
                    role="radio"
                    aria-checked={isSelected}
                    className={`target-picker-item ${isSelected ? 'selected' : ''}`}
                    data-testid={`project-option-${project.id}`}
                    onClick={() => void onChangeProject(project.id)}
                  >
                    <span className="row-actions" style={{ minWidth: 0, gap: 6 }}>
                      {project.host_kind === 'node' && (
                        <span
                          className={`status-dot ${
                            avail.reason === 'ok'
                              ? 'online'
                              : avail.reason === 'halted' || avail.reason === 'drift'
                                ? 'danger'
                                : ''
                          }`}
                        />
                      )}
                      <ProjectGlyph icon={project.icon} color={project.color} size={14} />
                      <span style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                        {project.name}
                      </span>
                    </span>
                    <span className="row-actions" style={{ gap: 4 }}>
                      {hostBadge && <span className="badge mono">{hostBadge}</span>}
                      {project.host_kind === 'node' && (
                        <span
                          className={`badge mono ${
                            avail.reason === 'ok'
                              ? 'badge-success'
                              : avail.reason === 'halted' || avail.reason === 'drift'
                                ? 'badge-danger'
                                : ''
                          }`}
                        >
                          {avail.label}
                        </span>
                      )}
                    </span>
                  </button>
                );
              })}
            </div>
          </div>

          <div className="field">
            <span className="field-label">Model Speed</span>
            <div className="segmented" role="group" aria-label="Model Speed">
              {(
                [
                  { id: 'fast', label: 'Fast' },
                  { id: '', label: 'Auto' },
                  { id: 'deep', label: 'Deep' },
                ] as const
              ).map((opt) => (
                <button
                  key={opt.label}
                  type="button"
                  className="segmented-btn"
                  aria-pressed={tierHint === opt.id}
                  onClick={() => setTierHint(opt.id)}
                >
                  {opt.label}
                </button>
              ))}
            </div>
          </div>

          <div className="field">
            <span className="field-label">Reasoning Effort</span>
            <div className="segmented" role="group" aria-label="Reasoning Effort" style={{ flexWrap: 'wrap' }}>
              {CANONICAL_REASONING_EFFORTS.map((opt) => (
                <button
                  key={opt.label}
                  type="button"
                  className="segmented-btn"
                  aria-pressed={effortHint === opt.id}
                  onClick={() => setEffortHint(opt.id)}
                >
                  {opt.label}
                </button>
              ))}
            </div>
          </div>

          <div className="field">
            <div className="row-actions" style={{ justifyContent: 'space-between' }}>
              <span className="field-label">Follow-up Delivery</span>
              {deliveryModeOverride && (
                <button
                  type="button"
                  className="btn btn-ghost btn-sm"
                  style={{ minHeight: 24, padding: '0 6px' }}
                  data-testid="tune-delivery-use-default"
                  onClick={() => void onChangeDeliveryMode('default')}
                >
                  Use default
                </button>
              )}
            </div>
            <div className="segmented" role="group" aria-label="Follow-up Delivery">
              {(['steer', 'queue', 'interrupt'] as const).map((m) => (
                <button
                  key={m}
                  type="button"
                  className="segmented-btn"
                  aria-pressed={deliveryMode === m}
                  onClick={() => void onChangeDeliveryMode(m)}
                >
                  {m.charAt(0).toUpperCase() + m.slice(1)}
                </button>
              ))}
            </div>
            <span className="field-hint">{DELIVERY_MODE_HELP[deliveryMode]}</span>
          </div>

          {onChangeSessionSecurity && (
            <>
              <div className="field">
                <span className="field-label">
                  Approval (this chat){' '}
                  {sessionApprovalMode ? (
                    <span className="mono" style={{ fontWeight: 400, opacity: 0.75 }}>
                      · {sessionApprovalMode} ({sessionApprovalSource || 'config'})
                    </span>
                  ) : null}
                </span>
                <div className="segmented" role="group" aria-label="Approval mode for this chat">
                  {(
                    [
                      { id: '', label: 'Inherit' },
                      { id: 'strict', label: 'Strict' },
                      { id: 'auto_safe', label: 'Auto Safe' },
                      { id: 'bypass', label: 'Bypass' },
                    ] as const
                  ).map((opt) => (
                    <button
                      key={opt.label}
                      type="button"
                      className="segmented-btn"
                      aria-pressed={(sessionApprovalOverride || '') === opt.id}
                      onClick={() => void handleChangeSessionSecurity({ approval_mode: opt.id === '' ? null : opt.id })}
                    >
                      {opt.label}
                    </button>
                  ))}
                </div>
              </div>

              <div className="field">
                <span className="field-label">
                  Sandbox (this chat){' '}
                  {sessionSandboxMode ? (
                    <span className="mono" style={{ fontWeight: 400, opacity: 0.75 }}>
                      · {sessionSandboxMode} ({sessionSandboxSource || 'config'})
                      {sessionSandboxExpiresAt ? ` · until ${new Date(sessionSandboxExpiresAt).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })}` : ''}
                    </span>
                  ) : null}
                </span>
                <div className="segmented" role="group" aria-label="Sandbox mode for this chat">
                  <button
                    type="button"
                    className="segmented-btn"
                    aria-pressed={(sessionSandboxOverride || '') === ''}
                    onClick={() => void handleChangeSessionSecurity({ sandbox_mode: null })}
                  >
                    Inherit
                  </button>
                  <button
                    type="button"
                    className="segmented-btn"
                    aria-pressed={sessionSandboxOverride === 'enforce'}
                    onClick={() => void handleChangeSessionSecurity({ sandbox_mode: 'enforce' })}
                  >
                    Enforce
                  </button>
                  {(['15m', '30m', '1h'] as const).map((ttl) => (
                    <button
                      key={ttl}
                      type="button"
                      className="segmented-btn"
                      aria-pressed={false}
                      onClick={() => void handleChangeSessionSecurity({ sandbox_mode: 'none', sandbox_ttl: ttl })}
                    >
                      Admin {ttl}
                    </button>
                  ))}
                </div>
              </div>
            </>
          )}

          <div className="field">
            <div className="row-actions" style={{ justifyContent: 'space-between' }}>
              <label className="field-label" htmlFor="tune-skill-input">
                Pinned Skill
              </label>
              {skill && (
                <button
                  type="button"
                  className="btn btn-ghost btn-sm"
                  style={{ minHeight: 22, padding: '0 6px' }}
                  onClick={() => {
                    setSkill('');
                    setSkillQuery('');
                  }}
                >
                  Clear
                </button>
              )}
            </div>
            {availableSkills.length > 0 ? (
              <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }} data-testid="tune-skill-picker">
                <input
                  id="tune-skill-input"
                  className="input input-sm"
                  value={skillQuery}
                  onChange={(e) => setSkillQuery(e.target.value)}
                  placeholder="Search installed skills..."
                  aria-label="Search installed skills"
                />
                <div className="target-picker-list" role="listbox" aria-label="Installed skills" style={{ maxHeight: 132 }}>
                  <button
                    type="button"
                    role="option"
                    aria-selected={skill === ''}
                    className={`target-picker-item ${skill === '' ? 'selected' : ''}`}
                    onClick={() => setSkill('')}
                  >
                    <span>None (automatic)</span>
                  </button>
                  {availableSkills
                    .filter((item) => {
                      const q = skillQuery.trim().toLowerCase();
                      if (!q) return true;
                      return (
                        item.name.toLowerCase().includes(q) ||
                        (item.description || '').toLowerCase().includes(q)
                      );
                    })
                    .map((item) => (
                      <button
                        key={item.name}
                        type="button"
                        role="option"
                        aria-selected={skill === item.name}
                        className={`target-picker-item ${skill === item.name ? 'selected' : ''}`}
                        onClick={() => setSkill(item.name)}
                      >
                        <span style={{ fontWeight: 500 }}>{item.name}</span>
                        {item.description && (
                          <span className="field-hint" style={{ overflow: 'hidden', textOverflow: 'ellipsis', whiteSpace: 'nowrap' }}>
                            {item.description}
                          </span>
                        )}
                      </button>
                    ))}
                </div>
              </div>
            ) : (
              <input
                id="tune-skill-input"
                className="input input-sm mono"
                value={skill}
                onChange={(e) => setSkill(e.target.value)}
                placeholder="No skills installed yet"
              />
            )}
          </div>

          <div className="row-actions" style={{ justifyContent: 'space-between' }}>
            <button
              type="button"
              className="btn btn-sm"
              onClick={() => {
                setTuneOpen(false);
                onOpenRewind();
              }}
            >
              <HistoryIcon size={14} />
              <span>Checkpoints</span>
            </button>
            <button
              type="button"
              className="btn btn-ghost btn-sm"
              onClick={() => {
                setTierHint('');
                setEffortHint('');
                setSkill('');
              }}
            >
              Reset
            </button>
          </div>
        </div>
      )}

      {turnActive && (
        <div className="active-turn-bar" data-testid="active-turn-controls">
          <div className="row-actions">
            <span className="badge badge-accent">Turn Running</span>
            <div className="segmented" role="group" aria-label="Active delivery mode">
              {(['steer', 'queue', 'interrupt'] as const).map((m) => (
                <button
                  key={m}
                  type="button"
                  className="segmented-btn"
                  aria-pressed={deliveryMode === m}
                  onClick={() => void onChangeDeliveryMode(m)}
                >
                  {m.charAt(0).toUpperCase() + m.slice(1)}
                </button>
              ))}
            </div>
          </div>
          <button type="button" className="btn btn-danger btn-sm" onClick={() => void onCancelTurn()}>
            <StopCircleIcon size={15} />
            <span>Stop</span>
          </button>
        </div>
      )}

      {hasOverrides && (
        <div className="override-chips-row" data-testid="active-override-chips">
          {tierHint && (
            <span className="override-chip">
              <span>Speed: {tierHint}</span>
              <button type="button" aria-label="Remove speed override" onClick={() => setTierHint('')}>
                <XIcon size={12} />
              </button>
            </span>
          )}
          {effortHint && (
            <span className="override-chip">
              <span>Effort: {effortHint}</span>
              <button type="button" aria-label="Remove effort override" onClick={() => setEffortHint('')}>
                <XIcon size={12} />
              </button>
            </span>
          )}
          {skill.trim() && (
            <span className="override-chip mono">
              <span>skill:{skill.trim()}</span>
              <button type="button" aria-label="Remove pinned skill" onClick={() => setSkill('')}>
                <XIcon size={12} />
              </button>
            </span>
          )}
          {attachments.map((att) => (
            <span key={att.primary_artifact_id} className="override-chip mono">
              <span>{att.filename || att.primary_artifact_id}</span>
              <button
                type="button"
                aria-label={`Remove attachment ${att.filename || att.primary_artifact_id}`}
                onClick={() =>
                  setAttachments((prev) => prev.filter((a) => a.primary_artifact_id !== att.primary_artifact_id))
                }
              >
                <XIcon size={12} />
              </button>
            </span>
          ))}
        </div>
      )}

      {askAbout && (
        <div className="composer-about-quote" role="region" aria-label="Quoted update" data-testid="composer-about-quote">
          <div className="composer-about-quote-body">
            <span className="composer-about-quote-label">Asking about</span>
            <span className="composer-about-quote-title">{askAbout.title}</span>
            {askAbout.preview && askAbout.preview !== askAbout.title && (
              <p className="composer-about-quote-preview">{askAbout.preview}</p>
            )}
            {askAbout.outside && (
              <span className="inbox-chip inbox-chip-warn">
                This includes text from outside. Read it carefully.
              </span>
            )}
          </div>
          {onClearAskAbout && (
            <button
              type="button"
              className="btn btn-ghost btn-icon"
              aria-label="Remove quoted update"
              onClick={onClearAskAbout}
            >
              <XIcon size={14} />
            </button>
          )}
        </div>
      )}

      <div className="composer-capsule" data-testid="composer-capsule">
        <input
          ref={fileInputRef}
          type="file"
          aria-label="Attach file"
          style={{ display: 'none' }}
          onChange={(e) => void handleFileChange(e)}
        />

        <textarea
          ref={textareaRef}
          className="composer-input"
          rows={1}
          aria-label="Message Aura"
          placeholder={
            activeProject
              ? `Message Aura in ${activeProject.name}...`
              : 'Message Aura or type / for commands...'
          }
          value={text}
          onChange={(e) => {
            const nextVal = e.target.value;
            userTypedRef.current = true;
            setText(nextVal);
            setSlashIndex(0);
            persistDraftText(nextVal);
          }}
          onKeyDown={handleKeyDown}
        />

        <div className="composer-actions-bar">
          <div className="composer-actions-left">
            <button
              type="button"
              className="btn btn-ghost btn-icon"
              aria-label="Attach file"
              title="Attach file"
              disabled={uploading}
              onClick={() => fileInputRef.current?.click()}
            >
              <PaperclipIcon size={16} />
            </button>

            <button
              type="button"
              className="btn btn-ghost btn-sm"
              aria-label="Tune"
              aria-expanded={tuneOpen}
              onClick={() => setTuneOpen((v) => !v)}
            >
              <SlidersIcon size={14} />
              <span>Tune</span>
            </button>
          </div>

          <div className="composer-actions-right">
            <button
              type="button"
              className="btn btn-ghost btn-icon"
              aria-label="Toggle Talk Mode"
              title="Talk Mode"
              onClick={onToggleTalk}
            >
              <MicIcon size={16} />
            </button>

            <button
              type="button"
              className="btn btn-primary btn-icon composer-send-btn"
              aria-label="Send message"
              title="Send message"
              disabled={
                sending ||
                projectBlocked ||
                (askAbout ? !text.trim() : !text.trim() && attachments.length === 0)
              }
              onClick={() => void handleSend()}
            >
              <SendIcon size={15} />
            </button>
          </div>
        </div>
      </div>
    </div>
  );
}
