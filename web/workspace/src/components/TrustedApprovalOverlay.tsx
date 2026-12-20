import { useState } from 'react';
import type { ApprovalCard, ClarificationItem } from '../api/types';
import { AlertTriangleIcon, FingerprintIcon, ShieldLockIcon } from './Icons';

interface TrustedApprovalOverlayProps {
  approvals: ApprovalCard[];
  clarifications: ClarificationItem[];
  onResolveApproval: (
    card: ApprovalCard,
    action: 'approve' | 'deny' | 'allow_standing' | 'allow_scoped',
  ) => Promise<void>;
  onAnswerClarification: (item: ClarificationItem, freeText: string, selectedOption?: string) => Promise<void>;
}

export function TrustedApprovalOverlay({
  approvals,
  clarifications,
  onResolveApproval,
  onAnswerClarification,
}: TrustedApprovalOverlayProps) {
  const [busyId, setBusyId] = useState<string | null>(null);
  const [expandedId, setExpandedId] = useState<string | null>(null);
  const [answers, setAnswers] = useState<Record<string, string>>({});
  const [error, setError] = useState<string | null>(null);

  if (approvals.length === 0 && clarifications.length === 0) {
    return null;
  }

  const runApproval = async (
    card: ApprovalCard,
    action: 'approve' | 'deny' | 'allow_standing' | 'allow_scoped',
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

  const runClarification = async (item: ClarificationItem, selected?: string) => {
    const text = (selected ?? answers[item.token_id] ?? '').trim();
    if (!text) return;
    setError(null);
    setBusyId(item.token_id);
    try {
      await onAnswerClarification(item, text, selected);
      setAnswers((prev) => ({ ...prev, [item.token_id]: '' }));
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

      {approvals.map((card) => (
        <div key={card.token_id} className="trusted-approval-card" data-testid={`approval-card-${card.token_id}`}>
          <div className="card-header">
            <div className="row-actions">
              <span className="trusted-chrome-tag">
                <ShieldLockIcon size={13} />
                <span>Trusted Approval · {card.risk_class || 'high'}</span>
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

          <div style={{ fontSize: 13.5 }}>{card.card_text}</div>

          {card.full_arguments && (
            <div>
              <button
                type="button"
                className="btn btn-ghost btn-sm"
                onClick={() => setExpandedId(expandedId === card.token_id ? null : card.token_id)}
              >
                {expandedId === card.token_id ? 'Hide Full Arguments' : 'Inspect Full Arguments'}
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
              onClick={() => void runApproval(card, 'deny')}
            >
              Deny
            </button>
            {card.scoped_grant_label && (
              <button
                type="button"
                className="btn btn-sm"
                disabled={busyId === card.token_id}
                onClick={() => void runApproval(card, 'allow_scoped')}
              >
                Allow Scoped ({card.scoped_grant_label})
              </button>
            )}
            <button
              type="button"
              className="btn btn-primary btn-sm"
              disabled={busyId === card.token_id}
              onClick={() => void runApproval(card, 'approve')}
            >
              {card.unlock_required && <FingerprintIcon size={14} />}
              <span>{card.unlock_required ? 'Unlock & Approve' : 'Approve'}</span>
            </button>
          </div>
        </div>
      ))}

      {clarifications.map((item) => {
        const q = item.questions?.[item.current_index] || item.questions?.[0];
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
                    ? `Specialist Clarification · ${item.specialist_name || item.specialist_id || 'Staff'}`
                    : 'Clarification Needed'}
                </span>
              </span>
            </div>
            <div style={{ fontWeight: 600, fontSize: 14 }}>{q?.question || 'Input required'}</div>
            {q?.context && <div className="field-hint">{q.context}</div>}
            {q?.options && q.options.length > 0 && (
              <div className="row-actions">
                {q.options.map((opt, idx) => {
                  const label = typeof opt === 'string' ? opt : opt.label;
                  const val = typeof opt === 'string' ? opt : opt.value || opt.label;
                  return (
                    <button
                      key={`${idx}-${label}`}
                      type="button"
                      className="btn btn-sm"
                      disabled={busyId === item.token_id}
                      onClick={() => void runClarification(item, val)}
                    >
                      {label}
                    </button>
                  );
                })}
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
