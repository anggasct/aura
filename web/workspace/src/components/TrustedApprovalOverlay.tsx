import { useState } from 'react';
import type { ApprovalCard, ApprovalResolveAction, ClarificationItem, SandboxPosture } from '../api/types';
import { AlertTriangleIcon, FingerprintIcon, ServerNodeIcon, ShieldLockIcon } from './Icons';

export const CLARIFICATION_MULTI_DONE_SENTINEL = '__aura_clarification_done__';

interface TrustedApprovalOverlayProps {
  approvals: ApprovalCard[];
  clarifications: ClarificationItem[];
  onResolveApproval: (
    card: ApprovalCard,
    action: ApprovalResolveAction,
  ) => Promise<void>;
  onAnswerClarification: (item: ClarificationItem, freeText: string, selectedOption?: string) => Promise<void>;
  onLoadFullArguments?: (card: ApprovalCard) => Promise<void>;
}

interface ParsedApprovalMeta {
  project?: string;
  targetNode?: string;
  folder?: string;
  containment?: SandboxPosture | string;
  role?: string;
  meshNodeId?: string;
  meshSigFp?: string;
  meshKemFp?: string;
}

function extractLineValue(text: string, prefix: string): string | undefined {
  const pattern = new RegExp(`^${prefix}\\s*:\\s*(.+)$`, 'im');
  const match = pattern.exec(text);
  return match?.[1]?.trim() || undefined;
}

function parseApprovalMeta(card: ApprovalCard): ParsedApprovalMeta {
  const text = card.card_text || '';
  const targetNode =
    card.target_device_name || card.target_device_id
      ? [
          card.target_device_name || card.target_device_id,
          card.target_device_name && card.target_device_id ? `(${card.target_device_id})` : '',
          card.target_os_platform ? `· ${card.target_os_platform}` : '',
        ]
          .filter(Boolean)
          .join(' ')
      : extractLineValue(text, 'Target Node');

  const project = extractLineValue(text, 'Project');
  const folder =
    card.workspace_alias || card.workspace_root_path
      ? [
          card.workspace_alias,
          card.workspace_root_path ? `(${card.workspace_root_path})` : '',
        ]
          .filter(Boolean)
          .join(' ')
      : extractLineValue(text, 'Folder') || extractLineValue(text, 'Workspace');

  const containment = card.sandbox_posture || extractLineValue(text, 'Containment');
  const role = card.requested_role || extractLineValue(text, 'Role');
  const meshNodeId = card.mesh_node_id || extractLineValue(text, 'Mesh Node');
  const meshSigFp = card.mesh_sig_fingerprint || extractLineValue(text, 'Mesh Sig Key');
  const meshKemFp = card.mesh_kem_fingerprint || extractLineValue(text, 'Mesh KEM Key');

  return { project, targetNode, folder, containment, role, meshNodeId, meshSigFp, meshKemFp };
}

function formatContainmentLabel(posture: string): { label: string; isLandlock: boolean } {
  const lower = posture.toLowerCase();
  if (lower.includes('linux_landlock') || lower.includes('landlock')) {
    return { label: 'linux_landlock · Kernel Sandbox', isLandlock: true };
  }
  return { label: 'host_os_core · Host-OS Containment', isLandlock: false };
}

export function TrustedApprovalOverlay({
  approvals,
  clarifications,
  onResolveApproval,
  onAnswerClarification,
  onLoadFullArguments,
}: TrustedApprovalOverlayProps) {
  const [busyId, setBusyId] = useState<string | null>(null);
  const [loadingFullId, setLoadingFullId] = useState<string | null>(null);
  const [expandedId, setExpandedId] = useState<string | null>(null);
  const [viewedFullIds, setViewedFullIds] = useState<Record<string, boolean>>({});
  const [answers, setAnswers] = useState<Record<string, string>>({});
  const [error, setError] = useState<string | null>(null);

  if (approvals.length === 0 && clarifications.length === 0) {
    return null;
  }

  const runApproval = async (
    card: ApprovalCard,
    action: ApprovalResolveAction,
  ) => {
    setError(null);
    setBusyId(card.token_id);
    try {
      await onResolveApproval(card, action);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Approval action failed');
    } finally {
      setBusyId(null);
    }
  };

  const loadFullArguments = async (card: ApprovalCard) => {
    if (!onLoadFullArguments) return;
    setError(null);
    setLoadingFullId(card.token_id);
    try {
      await onLoadFullArguments(card);
      setExpandedId(card.token_id);
      setViewedFullIds((prev) => ({ ...prev, [card.token_id]: true }));
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to load full arguments');
    } finally {
      setLoadingFullId(null);
    }
  };

  const runClarification = async (item: ClarificationItem, selected?: string) => {
    const isMultiDone = selected === CLARIFICATION_MULTI_DONE_SENTINEL;
    const text = isMultiDone ? '' : (selected ?? answers[item.token_id] ?? '').trim();
    if (!isMultiDone && !text) return;
    setError(null);
    setBusyId(item.token_id);
    try {
      await onAnswerClarification(item, text, selected);
      if (!selected) {
        setAnswers((prev) => ({ ...prev, [item.token_id]: '' }));
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to submit clarification answer');
    } finally {
      setBusyId(null);
    }
  };

  return (
    <section
      className="trusted-overlay-stack"
      aria-label="Trusted operator approvals and clarifications"
      data-testid="trusted-approval-overlay"
    >
      {error && (
        <div className="banner banner-danger" role="alert">
          <span>{error}</span>
          <button type="button" className="btn btn-ghost btn-sm" onClick={() => setError(null)}>
            Dismiss
          </button>
        </div>
      )}

      {approvals.map((card) => {
        const meta = parseApprovalMeta(card);
        const hasTargetMeta = Boolean(
          meta.project ||
            meta.targetNode ||
            meta.folder ||
            meta.containment ||
            meta.role ||
            meta.meshSigFp ||
            meta.meshKemFp,
        );
        const containmentInfo = meta.containment ? formatContainmentLabel(meta.containment) : null;
        const ask = card.ask;
        const requiresFullView = Boolean(card.full_view_required || ask?.detail_truncated);
        const hasFullArgs = Boolean(card.full_arguments && card.full_arguments.length > 0);
        const fullViewPending = requiresFullView && !hasFullArgs;
        const fullViewBlocked = requiresFullView && (!hasFullArgs || !viewedFullIds[card.token_id]);

        return (
          <div key={card.token_id} className="trusted-approval-card" data-testid={`approval-card-${card.token_id}`}>
            <div className="card-header">
              <div className="row-actions">
                <span className="trusted-chrome-tag">
                  <ShieldLockIcon size={13} />
                  <span>
                    Trusted Approval · {card.kind === 'device_pair' ? 'Device & Mesh Pairing' : card.risk_class || 'high'}
                  </span>
                </span>
                <code className="mono" style={{ fontWeight: 700, fontSize: 13 }}>
                  {card.tool_name}
                </code>
                {card.taint_source && (
                  <span className="badge badge-danger">
                    <AlertTriangleIcon size={12} /> Tainted: {card.taint_source}
                  </span>
                )}
              </div>
              <span className="mono" style={{ fontSize: 11.5, color: 'var(--ink-muted)' }}>
                sha256:{card.arguments_digest.slice(0, 12)}
              </span>
            </div>

            {hasTargetMeta && (
              <div className="approval-meta-strip" data-testid={`approval-meta-${card.token_id}`}>
                {meta.project && (
                  <div className="approval-meta-row">
                    <span className="approval-meta-label">Project</span>
                    <strong className="mono" style={{ fontSize: 12.5 }}>
                      {meta.project}
                    </strong>
                  </div>
                )}
                {meta.targetNode && (
                  <div className="approval-meta-row">
                    <span className="approval-meta-label">Target Node</span>
                    <span className="row-actions mono" style={{ fontSize: 12.5 }}>
                      <ServerNodeIcon size={13} />
                      <strong>{meta.targetNode}</strong>
                    </span>
                  </div>
                )}
                {meta.folder && (
                  <div className="approval-meta-row">
                    <span className="approval-meta-label">Folder</span>
                    <code className="mono" style={{ fontSize: 12.5 }}>
                      {meta.folder}
                    </code>
                  </div>
                )}
                {containmentInfo && (
                  <div className="approval-meta-row">
                    <span className="approval-meta-label">Containment</span>
                    <span
                      className={`badge mono ${containmentInfo.isLandlock ? 'badge-success' : 'badge-warn'}`}
                    >
                      {containmentInfo.label}
                    </span>
                  </div>
                )}
                {meta.role && (
                  <div className="approval-meta-row">
                    <span className="approval-meta-label">Device Role</span>
                    <span className="badge badge-node mono">{meta.role}</span>
                  </div>
                )}
                {(meta.meshNodeId || meta.meshSigFp || meta.meshKemFp) && (
                  <div className="approval-meta-row">
                    <span className="approval-meta-label">E2EE Mesh Enrollment</span>
                    <div className="row-actions" style={{ gap: 6 }}>
                      {meta.meshNodeId && <span className="badge badge-global mono">Node: {meta.meshNodeId}</span>}
                      {card.mesh_role && <span className="badge mono">role: {card.mesh_role}</span>}
                      {meta.meshSigFp && <span className="badge mono">sig: {meta.meshSigFp}</span>}
                      {meta.meshKemFp && <span className="badge mono">kem: {meta.meshKemFp}</span>}
                    </div>
                  </div>
                )}
              </div>
            )}

            {card.pairing ? (
              <div
                style={{ display: 'flex', flexDirection: 'column', gap: 10 }}
                data-testid={`approval-pairing-${card.token_id}`}
              >
                {(() => {
                  const p = card.pairing;
                  const isNode = p.role === 'executor' || p.role === 'standalone' || Boolean(p.mesh);
                  const isPhone = !isNode && (p.platform === 'android' || p.platform === 'ios');
                  const title = isNode
                    ? 'Connect this computer to your Aura?'
                    : isPhone
                      ? 'Is this your phone?'
                      : 'Connect this device to your Aura?';
                  const compareHint = isPhone
                    ? 'Make sure your phone shows the same number.'
                    : 'The other device must show the same number.';
                  return (
                    <>
                      <strong style={{ fontSize: 15 }}>{title}</strong>
                      <div
                        className="row-actions"
                        style={{
                          justifyContent: 'space-between',
                          alignItems: 'center',
                          padding: '10px 12px',
                          border: '1px solid var(--border-subtle)',
                          borderRadius: 10,
                        }}
                      >
                        <div style={{ display: 'flex', flexDirection: 'column', gap: 2 }}>
                          <strong>{p.device_name}</strong>
                          <span className="field-hint">{p.platform}</span>
                          {isNode && p.role_label && (
                            <span className="field-hint">{p.role_label}</span>
                          )}
                        </div>
                        {p.match_number && (
                          <div style={{ textAlign: 'right' }}>
                            <div
                              className="mono"
                              style={{ fontSize: 28, fontWeight: 700, lineHeight: 1.1 }}
                              data-testid={`approval-match-number-${card.token_id}`}
                            >
                              {p.match_number}
                            </div>
                            <span className="field-hint">{compareHint}</span>
                          </div>
                        )}
                      </div>
                      {p.abilities.length > 0 && (
                        <div style={{ display: 'flex', flexDirection: 'column', gap: 4 }}>
                          <span className="field-label">What it will be able to do</span>
                          <ul style={{ margin: 0, paddingLeft: 18, fontSize: 13.5 }}>
                            {p.abilities.map((ability) => (
                              <li key={ability}>{ability}</li>
                            ))}
                          </ul>
                        </div>
                      )}
                      {p.mesh && (
                        <details style={{ fontSize: 12.5 }}>
                          <summary style={{ cursor: 'pointer', color: 'var(--ink-muted)' }}>
                            Technical details
                          </summary>
                          <div style={{ marginTop: 6, display: 'flex', flexDirection: 'column', gap: 4 }}>
                            <div className="mono">
                              Mesh Node: {p.mesh.node_id} ({p.mesh.mesh_role})
                            </div>
                            <div className="mono">
                              Signing key: {p.mesh.sig_alg}/{p.mesh.sig_key_prefix} · KEM: {p.mesh.kem_alg}/
                              {p.mesh.kem_key_prefix}
                            </div>
                            <div className="field-hint">{p.mesh.leader_notice}</div>
                          </div>
                        </details>
                      )}
                    </>
                  );
                })()}
              </div>
            ) : ask?.title ? (
              <div className="approval-ask-block" data-testid={`approval-ask-${card.token_id}`}>
                <strong className="approval-ask-title">{ask.title}</strong>
                {ask.from && <span className="approval-ask-from">{ask.from}</span>}
                {ask.outside && (
                  <div className="banner approval-ask-outside" role="note">
                    This includes text from outside. Read it carefully.
                  </div>
                )}
                {ask.detail && <div className="approval-ask-detail">{ask.detail}</div>}
                {ask.more && <div className="approval-ask-more">{ask.more}</div>}
                {ask.says && !ask.outside && (
                  <div className="approval-ask-says">Aura says: &apos;{ask.says}&apos;</div>
                )}
                {card.standing_allowed && ask.every && (
                  <div className="approval-ask-every">{ask.every}</div>
                )}
              </div>
            ) : (
              <div style={{ fontSize: 13.5, whiteSpace: 'pre-line' }}>{card.card_text}</div>
            )}

            {card.reviewer_assessment && (
              <div
                className="banner"
                role="note"
                data-testid={`reviewer-assessment-${card.token_id}`}
                style={{ fontSize: 12.5, padding: '8px 10px' }}
              >
                <div style={{ display: 'flex', flexDirection: 'column', gap: 2 }}>
                  <strong>
                    Action Reviewer Advisory:{' '}
                    {(() => {
                      const sig = (card.reviewer_assessment.signal || '').toLowerCase();
                      if (sig === 'routine' || sig === 'allow' || sig === 'safe' || sig === 'low_risk') return 'Looks safe';
                      if (sig === 'deny' || sig === 'block' || sig === 'high_risk') return 'High risk';
                      if (sig === 'caution' || sig === 'warn' || sig === 'review') return 'Review carefully';
                      return card.reviewer_assessment.signal || 'Review carefully';
                    })()}
                  </strong>
                  {card.reviewer_assessment.summary && (
                    <span className="field-hint">{card.reviewer_assessment.summary}</span>
                  )}
                  {card.reviewer_assessment.matched_rule_ids && card.reviewer_assessment.matched_rule_ids.length > 0 && (
                    <span className="field-hint">
                      Matched {card.reviewer_assessment.matched_rule_ids.length} reviewer rule(s)
                    </span>
                  )}
                </div>
              </div>
            )}

            {fullViewPending && (
              <div>
                <button
                  type="button"
                  className="btn btn-sm"
                  disabled={loadingFullId === card.token_id || !onLoadFullArguments}
                  onClick={() => void loadFullArguments(card)}
                  data-testid={`approval-load-full-${card.token_id}`}
                >
                  {loadingFullId === card.token_id ? 'Loading everything…' : 'Show everything'}
                </button>
              </div>
            )}

            {card.full_arguments && (
              <div>
                <button
                  type="button"
                  className="btn btn-ghost btn-sm"
                  data-testid={`approval-toggle-full-${card.token_id}`}
                  onClick={() => {
                    const nextExpanded = expandedId === card.token_id ? null : card.token_id;
                    setExpandedId(nextExpanded);
                    if (nextExpanded === card.token_id) {
                      setViewedFullIds((prev) => ({ ...prev, [card.token_id]: true }));
                    }
                  }}
                >
                  {expandedId === card.token_id ? 'Hide Full Arguments' : 'Show everything'}
                </button>
                {expandedId === card.token_id && (
                  <pre
                    className="mono"
                    style={{
                      marginTop: 6,
                      padding: 10,
                      background: 'var(--bg-subtle)',
                      borderRadius: 8,
                      fontSize: 12,
                      overflowX: 'auto',
                    }}
                  >
                    {card.full_arguments}
                  </pre>
                )}
              </div>
            )}

            <div className="row-actions" style={{ justifyContent: 'flex-end' }}>
              <button
                type="button"
                className="btn btn-danger btn-sm"
                disabled={busyId === card.token_id}
                onClick={() => void runApproval(card, 'reject')}
              >
                Deny
              </button>
              {card.scoped_grant_label && (
                <button
                  type="button"
                  className="btn btn-sm"
                  disabled={busyId === card.token_id || fullViewBlocked}
                  onClick={() => void runApproval(card, 'allow_scoped')}
                >
                  Allow Scoped ({card.scoped_grant_label})
                </button>
              )}
              {card.standing_allowed && !card.scoped_grant_label && (
                <button
                  type="button"
                  className="btn btn-sm"
                  disabled={busyId === card.token_id || fullViewBlocked}
                  onClick={() => void runApproval(card, 'allow_standing')}
                  data-testid={`approval-standing-${card.token_id}`}
                >
                  Allow without asking
                </button>
              )}
              <button
                type="button"
                className="btn btn-primary btn-sm"
                disabled={busyId === card.token_id || fullViewBlocked}
                onClick={() => void runApproval(card, 'approve')}
              >
                {card.unlock_required && <FingerprintIcon size={14} />}
                <span>{card.unlock_required ? 'Unlock & Approve' : 'Approve'}</span>
              </button>
            </div>
          </div>
        );
      })}

      {clarifications.map((item) => {
        const q = item.questions?.[item.current_index] || item.questions?.[0];
        const draftEntry = q?.id
          ? (item.draft_answers?.[q.id] as { selected?: string[] } | undefined)
          : undefined;
        const selectedLabels = Array.isArray(draftEntry?.selected) ? draftEntry.selected : [];
        return (
          <div
            key={item.token_id}
            className="trusted-approval-card"
            style={{ borderColor: 'var(--border-focus)' }}
            data-testid={`clarification-card-${item.token_id}`}
          >
            <div className="row-actions">
              <span className="trusted-chrome-tag">
                <ShieldLockIcon size={13} />
                <span>
                  {item.kind === 'staff'
                    ? `Delegated Clarification · ${item.specialist_name || item.specialist_id || 'Persona'}`
                    : 'Clarification Needed'}
                </span>
              </span>
            </div>
            <div style={{ fontWeight: 600, fontSize: 14 }}>{q?.prompt || q?.question || 'Input required'}</div>
            {q?.context && <div className="field-hint">{q.context}</div>}
            {q?.options && q.options.length > 0 && (
              <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
                <div className="row-actions" style={{ flexWrap: 'wrap' }}>
                  {q.options.map((opt, idx) => {
                    const label = typeof opt === 'string' ? opt : opt.label;
                    const val = typeof opt === 'string' ? opt : opt.value || opt.label;
                    const description = typeof opt === 'string' ? undefined : opt.description;
                    const recommended = typeof opt === 'string' ? false : Boolean(opt.recommended);
                    const isSelected = Boolean(q.multi_select && selectedLabels.includes(label));
                    return (
                      <button
                        key={`${idx}-${label}`}
                        type="button"
                        className={`btn btn-sm ${isSelected ? 'btn-primary' : ''}`}
                        aria-pressed={q.multi_select ? isSelected : undefined}
                        title={description}
                        disabled={busyId === item.token_id}
                        onClick={() => void runClarification(item, val)}
                      >
                        <span>{label}</span>
                        {recommended && (
                          <span className="badge badge-accent" style={{ marginLeft: 4 }}>
                            Recommended
                          </span>
                        )}
                      </button>
                    );
                  })}
                  {q.multi_select && (
                    <button
                      type="button"
                      className="btn btn-primary btn-sm"
                      disabled={busyId === item.token_id || selectedLabels.length === 0}
                      onClick={() => void runClarification(item, CLARIFICATION_MULTI_DONE_SENTINEL)}
                    >
                      Done
                    </button>
                  )}
                </div>
                {q.options.some((opt) => typeof opt !== 'string' && Boolean(opt.description)) && (
                  <div style={{ display: 'flex', flexDirection: 'column', gap: 2 }}>
                    {q.options.map((opt, idx) => {
                      if (typeof opt === 'string' || !opt.description) return null;
                      return (
                        <div key={`desc-${idx}-${opt.label}`} className="field-hint" style={{ fontSize: 12 }}>
                          <strong>{opt.label}:</strong> {opt.description}
                        </div>
                      );
                    })}
                  </div>
                )}
              </div>
            )}
            <div className="row-actions">
              <input
                className="input input-sm"
                aria-label="Clarification response"
                placeholder="Type your answer..."
                value={answers[item.token_id] || ''}
                onChange={(e) => setAnswers((prev) => ({ ...prev, [item.token_id]: e.target.value }))}
                onKeyDown={(e) => {
                  if (e.key === 'Enter') {
                    e.preventDefault();
                    void runClarification(item);
                  }
                }}
              />
              <button
                type="button"
                className="btn btn-primary btn-sm"
                disabled={busyId === item.token_id || !(answers[item.token_id] || '').trim()}
                onClick={() => void runClarification(item)}
              >
                Send Answer
              </button>
            </div>
          </div>
        );
      })}
    </section>
  );
}
