import { useState, type Ref } from 'react';
import type { AuraWorkspaceClient } from '../../api/client';
import type {
  ApprovalResolveAction,
  AskAboutContext,
  InboxItem,
  UnlockProof,
} from '../../api/types';
import { Button } from '../../components/ui';
import { AuraApiError } from '../../platform/bridge';

export interface InboxItemCardProps {
  item: InboxItem;
  client: AuraWorkspaceClient;
  deviceId?: string;
  disconnected?: boolean;
  settled?: boolean;
  compact?: boolean;
  decidedElsewhereText?: string;
  onResolved: (item: InboxItem, note?: string) => void;
  onOpenSession?: (sessionId: string) => void;
  onOpenAutomation?: (jobId: string) => void;
  onAskAbout?: (ctx: AskAboutContext) => void;
  onStartRewind?: (item: InboxItem) => void;
  headingRef?: Ref<HTMLHeadingElement>;
}

function isUnlockCancelled(err: unknown): boolean {
  if (err instanceof DOMException && err.name === 'NotAllowedError') return true;
  if (err instanceof Error) {
    const msg = err.message.toLowerCase();
    return msg.includes('cancel') || msg.includes('abort') || msg.includes('notallowederror');
  }
  return false;
}

function isConflictError(err: unknown): boolean {
  return err instanceof AuraApiError && err.status === 409;
}

function isExpiredError(err: unknown): boolean {
  return (
    err instanceof AuraApiError &&
    (err.status === 410 || err.code === 'approval_expired' || err.code === 'clarification_expired')
  );
}

function formatSettledStatus(status: string): string {
  switch (status.trim().toLowerCase()) {
    case 'seen':
      return 'Read';
    case 'approved':
      return 'Allowed';
    case 'denied':
      return 'Denied';
    case 'answered':
      return 'Answered';
    case 'resolved':
      return 'Done';
    case 'expired':
      return 'Expired';
    case 'cancelled':
      return 'Cancelled';
    default: {
      const cleaned = status.trim().replace(/_/g, ' ');
      return cleaned ? cleaned.charAt(0).toUpperCase() + cleaned.slice(1) : '';
    }
  }
}

export function InboxItemCard({
  item,
  client,
  deviceId,
  disconnected = false,
  settled = false,
  compact = false,
  decidedElsewhereText,
  onResolved,
  onOpenSession,
  onOpenAutomation,
  onAskAbout,
  onStartRewind,
  headingRef,
}: InboxItemCardProps) {
  const [busy, setBusy] = useState(false);
  const [errorText, setErrorText] = useState<string | null>(null);
  const [cancelledNotice, setCancelledNotice] = useState(false);
  const [expiredNotice, setExpiredNotice] = useState(item.status === 'expired');
  const [showEverything, setShowEverything] = useState(false);
  const [fullArgsText, setFullArgsText] = useState<string | null>(item.full_arguments || null);
  const [fullArgsLoading, setFullArgsLoading] = useState(false);
  const [fullArgsViewed, setFullArgsViewed] = useState(false);
  const [showInsteadInput, setShowInsteadInput] = useState(false);
  const [insteadText, setInsteadText] = useState('');
  const [pairingCode, setPairingCode] = useState('');
  const [replyText, setReplyText] = useState('');
  const [limitUSD, setLimitUSD] = useState('10');
  const [goalBudgetUSD, setGoalBudgetUSD] = useState(() => {
    const cur = item.goal?.budget_micros ? Math.ceil(item.goal.budget_micros / 1_000_000) : 5;
    return String(cur + 5);
  });
  const [selectedOptions, setSelectedOptions] = useState<Record<number, string[]>>({});
  const [freeAnswers, setFreeAnswers] = useState<Record<number, string>>({});
  const [staffAnswer, setStaffAnswer] = useState('');

  const disabled = busy || disconnected || Boolean(decidedElsewhereText) || expiredNotice;
  const requiresFullView = Boolean(item.full_view_required);
  const fullViewBlocked = requiresFullView && !fullArgsViewed;
  const allowDisabled = disabled || fullViewBlocked;
  const previewLines = item.preview_lines || [];
  const hasCollapsedPreview = previewLines.length > 3 && !showEverything;
  const visiblePreviewLines = hasCollapsedPreview ? previewLines.slice(0, 3) : previewLines;
  const showStandingOption =
    !settled &&
    item.kind === 'permission' &&
    Boolean(item.can_allow_standing);

  async function loadFullDetails() {
    setShowEverything(true);
    if (fullArgsText) {
      setFullArgsViewed(true);
      return;
    }
    const tokenId = item.token_id || item.id;
    if (!requiresFullView || !tokenId) {
      setFullArgsViewed(true);
      return;
    }
    setFullArgsLoading(true);
    setErrorText(null);
    try {
      const card = await client.getApproval(tokenId);
      setFullArgsText(card.full_arguments || card.card_text || previewLines.join('\n') || 'Full details loaded.');
      setFullArgsViewed(true);
    } catch (err) {
      setErrorText(err instanceof Error ? err.message : 'Could not load full details.');
    } finally {
      setFullArgsLoading(false);
    }
  }

  async function runAction(fn: () => Promise<void>, onSuccessNote?: string) {
    setBusy(true);
    setErrorText(null);
    setCancelledNotice(false);
    try {
      await fn();
      onResolved(item, onSuccessNote);
    } catch (err) {
      if (isUnlockCancelled(err)) {
        setCancelledNotice(true);
      } else if (isExpiredError(err)) {
        setExpiredNotice(true);
      } else if (isConflictError(err)) {
        onResolved(item, 'Already allowed on another device');
      } else {
        setErrorText(err instanceof Error ? err.message : 'Could not complete that step.');
      }
    } finally {
      setBusy(false);
    }
  }

  async function resolveCard(action: ApprovalResolveAction, note?: string) {
    const tokenId = item.token_id || item.id;
    const argsDigest = item.request_digest || '';
    const prevDigest = item.preview_digest || '';
    await runAction(async () => {
      let unlockProof: UnlockProof | undefined;
      if (
        item.unlock_required &&
        (action === 'approve' || action === 'allow_standing' || action === 'allow_scoped')
      ) {
        const challenge = await client.challengeApproval(tokenId, action);
        unlockProof = await client.bridge.signUnlockChallenge({
          domain: 'approval',
          nonce: challenge.nonce,
          tokenId,
          deviceId: challenge.device_id || deviceId || '',
          argumentsDigest: argsDigest,
          previewDigest: prevDigest || undefined,
          action,
          webauthnOptions: challenge.webauthn_options,
        });
      }
      await client.resolveApproval(tokenId, {
        action,
        arguments_digest: argsDigest,
        preview_digest: prevDigest || undefined,
        unlock_proof: unlockProof,
        ...(note ? { note } : {}),
      });
    });
  }

  async function submitQuestion() {
    const detail = item.question;
    if (!detail) return;
    const tokenId = detail.token_id || item.token_id || item.id;
    if (detail.kind === 'staff') {
      const answer = staffAnswer.trim();
      if (!answer) {
        setErrorText('Write a short answer first.');
        return;
      }
      await runAction(async () => {
        await client.answerClarification(tokenId, { free_text: answer });
      });
      return;
    }
    const steps = detail.questions || [];
    if (steps.length === 0) {
      const text = (freeAnswers[0] || staffAnswer).trim();
      if (!text) {
        setErrorText('Write an answer first.');
        return;
      }
      await runAction(async () => {
        await client.answerClarification(tokenId, { status: 'answered', free_text: text });
      });
      return;
    }
    const answers = steps.map((step, idx) => ({
      id: step.id || `q-${idx}`,
      prompt: step.prompt,
      selected: selectedOptions[idx] || [],
      other_text: (freeAnswers[idx] || '').trim(),
    }));
    const hasAny = answers.some((a) => a.selected.length > 0 || a.other_text.length > 0);
    if (!hasAny) {
      setErrorText('Choose an option or write your own answer.');
      return;
    }
    await runAction(async () => {
      await client.answerClarification(tokenId, { status: 'answered', answers });
    });
  }

  function toggleQuestionOption(stepIdx: number, label: string, multiSelect?: boolean) {
    setSelectedOptions((prev) => {
      const current = prev[stepIdx] || [];
      if (multiSelect) {
        const next = current.includes(label)
          ? current.filter((x) => x !== label)
          : [...current, label];
        return { ...prev, [stepIdx]: next };
      }
      return { ...prev, [stepIdx]: [label] };
    });
  }

  const cardClass = [
    'inbox-card',
    item.group === 'problem' ? 'inbox-card-problem' : '',
    decidedElsewhereText ? 'inbox-card-resolved' : '',
  ]
    .filter(Boolean)
    .join(' ');

  return (
    <div data-testid={item.token_id ? `approval-card-${item.token_id}` : undefined}>
    <article
      className={cardClass}
      data-testid={`inbox-card-${item.kind}-${item.id}`}
      aria-busy={busy ? 'true' : undefined}
    >
      <div className="inbox-card-header">
        <div className="inbox-card-heading">
          <h3 className="inbox-card-title" ref={headingRef} tabIndex={headingRef ? -1 : undefined}>
            {item.title}
          </h3>
          <div className="inbox-card-meta">
            {item.actor_name && <span>{item.actor_name}</span>}
            {item.project_name && <span className="inbox-chip">{item.project_name}</span>}
            {item.session_title && !item.session_missing && <span>{item.session_title}</span>}
            {item.outside_content && (
              <span className="inbox-chip inbox-chip-warn" data-testid="inbox-outside-badge">
                {item.outside_label || 'From outside content'}
              </span>
            )}
            {settled && item.decided_by_device && (
              <span className="inbox-chip">By {item.decided_by_device}</span>
            )}
            {settled && (
              <span
                className={
                  item.status === 'approved' || item.status === 'answered' || item.status === 'resolved' || item.status === 'seen'
                    ? 'inbox-chip inbox-chip-ok'
                    : 'inbox-chip'
                }
              >
                {formatSettledStatus(item.status)}
              </span>
            )}
          </div>
        </div>
      </div>

      {decidedElsewhereText && (
        <div className="inbox-banner" role="status" data-testid="inbox-decided-elsewhere">
          {decidedElsewhereText}
        </div>
      )}

      {expiredNotice && !settled && (
        <div className="inbox-banner inbox-banner-warn" role="status">
          Nobody answered in time.
        </div>
      )}

      {cancelledNotice && (
        <div className="inbox-banner" role="status">
          Cancelled. Nothing changed.
        </div>
      )}

      {errorText && (
        <div className="inbox-banner inbox-banner-danger" role="alert">
          <span>{errorText}</span>
        </div>
      )}

      {item.session_missing && (
        <div className="inbox-banner" role="status">
          The chat where this started was deleted.
        </div>
      )}

      {!compact && (
        <div className="inbox-card-body">
          {item.kind === 'update' && item.update?.text ? (
            <div className="inbox-update-body">{item.update.text}</div>
          ) : (
            item.summary && item.summary.trim() !== item.title.trim() && (
              <p className="inbox-card-summary">{item.summary}</p>
            )
          )}
          {item.why && <p className="inbox-card-note">{item.why}</p>}
          {item.impact && <p className="inbox-card-note">{item.impact}</p>}

          {(visiblePreviewLines.length > 0 || (requiresFullView && !settled)) && (
            <div className="inbox-preview-box">
              {visiblePreviewLines.map((line, i) => (
                <div key={i}>{line}</div>
              ))}
              {fullArgsViewed && fullArgsText && (
                <pre data-testid="inbox-full-arguments">{fullArgsText}</pre>
              )}
              {(hasCollapsedPreview || (requiresFullView && !fullArgsViewed)) && (
                <div>
                  <button
                    type="button"
                    className="inbox-card-link"
                    disabled={fullArgsLoading}
                    onClick={() => void loadFullDetails()}
                  >
                    {fullArgsLoading ? 'Loading...' : 'Show everything'}
                  </button>
                </div>
              )}
            </div>
          )}

          {item.reviewer && (
            <div
              className="inbox-banner"
              data-testid={item.token_id ? `reviewer-assessment-${item.token_id}` : undefined}
            >
              <span>
                Safety check: {item.reviewer.flagged ? 'Flagged for review' : 'Looks safe'}
                {item.reviewer.summary ? ` — ${item.reviewer.summary}` : ''}
              </span>
            </div>
          )}

          {!settled && item.kind === 'guest_pairing' && (
            <div className="inbox-field-row">
              <label className="inbox-field-label" htmlFor={`pair-code-${item.id}`}>
                8-character pairing code
              </label>
              <input
                id={`pair-code-${item.id}`}
                className="inbox-input"
                type="text"
                value={pairingCode}
                onChange={(e) => setPairingCode(e.target.value)}
                placeholder="Enter code"
              />
            </div>
          )}

          {!settled && item.kind === 'visitor' && (
            <div className="inbox-field-row">
              <label className="inbox-field-label" htmlFor={`visitor-reply-${item.id}`}>
                Reply
              </label>
              <textarea
                id={`visitor-reply-${item.id}`}
                className="inbox-textarea"
                rows={2}
                value={replyText}
                onChange={(e) => setReplyText(e.target.value)}
                placeholder="Write a reply..."
              />
            </div>
          )}

          {!settled && item.kind === 'team_limit' && (
            <div className="inbox-field-row">
              <label className="inbox-field-label" htmlFor={`team-limit-${item.id}`}>
                Additional spending limit ($)
              </label>
              <input
                id={`team-limit-${item.id}`}
                className="inbox-input"
                type="number"
                min="1"
                step="1"
                value={limitUSD}
                onChange={(e) => setLimitUSD(e.target.value)}
              />
            </div>
          )}

          {!settled && item.kind === 'goal' && item.goal?.status === 'paused_budget' && (
            <div className="inbox-field-row">
              <label className="inbox-field-label" htmlFor={`goal-budget-${item.id}`}>
                New spending limit ($)
              </label>
              <input
                id={`goal-budget-${item.id}`}
                className="inbox-input"
                type="number"
                min="1"
                step="1"
                value={goalBudgetUSD}
                onChange={(e) => setGoalBudgetUSD(e.target.value)}
              />
            </div>
          )}

          {!settled && item.kind === 'question' && item.question && (
            <div className="inbox-options">
              {item.question.kind === 'staff' || !item.question.questions?.length ? (
                <div className="inbox-field-row">
                  <label className="inbox-field-label" htmlFor={`question-ans-${item.id}`}>
                    Your answer
                  </label>
                  <textarea
                    id={`question-ans-${item.id}`}
                    className="inbox-textarea"
                    rows={2}
                    value={staffAnswer}
                    onChange={(e) => setStaffAnswer(e.target.value)}
                    placeholder="Write your answer..."
                  />
                </div>
              ) : (
                item.question.questions.map((step, sIdx) => {
                  const chosen = selectedOptions[sIdx] || [];
                  return (
                    <div key={step.id || sIdx} className="inbox-field-row">
                      {step.prompt && <div className="inbox-field-label">{step.prompt}</div>}
                      {(step.options || []).map((opt, oIdx) => {
                        const checked = chosen.includes(opt.label);
                        const recommended = step.recommended_index === oIdx;
                        return (
                          <button
                            key={opt.label}
                            type="button"
                            className={`inbox-option${checked ? ' inbox-option-selected' : ''}`}
                            aria-pressed={checked}
                            onClick={() => toggleQuestionOption(sIdx, opt.label, step.multi_select)}
                          >
                            <span>{checked ? '[x]' : '[ ]'}</span>
                            <span>
                              <strong>{opt.label}</strong>
                              {recommended ? ' (Recommended)' : ''}
                              {opt.description ? ` — ${opt.description}` : ''}
                            </span>
                          </button>
                        );
                      })}
                      {(step.allow_free_text || !step.options?.length) && (
                        <input
                          type="text"
                          className="inbox-input"
                          value={freeAnswers[sIdx] || ''}
                          onChange={(e) =>
                            setFreeAnswers((prev) => ({ ...prev, [sIdx]: e.target.value }))
                          }
                          placeholder="Type your own answer..."
                        />
                      )}
                    </div>
                  );
                })
              )}
            </div>
          )}

          {showInsteadInput && !settled && (
            <div className="inbox-field-row">
              <label className="inbox-field-label" htmlFor={`instead-note-${item.id}`}>
                Tell Aura what to do instead
              </label>
              <input
                id={`instead-note-${item.id}`}
                className="inbox-input"
                type="text"
                value={insteadText}
                onChange={(e) => setInsteadText(e.target.value)}
                placeholder="Tell Aura what to do instead"
              />
              <div className="inbox-actions">
                <Button
                  variant="danger"
                  size="sm"
                  disabled={disabled}
                  onClick={() => resolveCard('reject', insteadText.trim() || undefined)}
                >
                  {busy ? 'Working...' : "Don't allow"}
                </Button>
                <Button
                  variant="ghost"
                  size="sm"
                  disabled={busy}
                  onClick={() => setShowInsteadInput(false)}
                >
                  Cancel
                </Button>
              </div>
            </div>
          )}
        </div>
      )}

      {!settled && !decidedElsewhereText && !expiredNotice && (
        <div className="inbox-actions">
          {(item.kind === 'permission' || item.kind === 'device' || item.kind === 'purchase') && (
            <>
              <Button
                variant="solid"
                size="sm"
                disabled={allowDisabled}
                onClick={() => resolveCard('approve')}
              >
                {busy
                  ? 'Working...'
                  : item.kind === 'purchase'
                    ? 'Approve purchase'
                    : item.kind === 'device'
                      ? 'Allow device'
                      : 'Allow once'}
              </Button>
              {showStandingOption && (
                <Button
                  variant="line"
                  size="sm"
                  disabled={allowDisabled}
                  onClick={() =>
                    resolveCard(
                      item.standing_rule_kind === 'exec_allow_rule' ? 'allow_scoped' : 'allow_standing',
                    )
                  }
                >
                  {item.standing_rule_kind === 'exec_allow_rule'
                    ? item.rule_label || 'Always allow'
                    : 'Allow for 7 days'}
                </Button>
              )}
              {(item.kind === 'permission' || item.kind === 'purchase') && !showInsteadInput ? (
                <Button
                  variant="danger"
                  size="sm"
                  disabled={disabled}
                  onClick={() => setShowInsteadInput(true)}
                >
                  Don&apos;t allow
                </Button>
              ) : item.kind === 'device' ? (
                <Button
                  variant="danger"
                  size="sm"
                  disabled={disabled}
                  onClick={() => resolveCard('reject')}
                >
                  Don&apos;t allow
                </Button>
              ) : null}
            </>
          )}

          {item.kind === 'guest_pairing' && (
            <>
              <Button
                variant="solid"
                size="sm"
                disabled={disabled || !pairingCode.trim()}
                onClick={() =>
                  runAction(async () => {
                    await client.executeUnlockedOperation(
                      'pairing.approve',
                      {
                        channel: item.device?.channel || item.subtitle || '',
                        code: pairingCode.trim(),
                      },
                      { deviceId },
                    );
                  })
                }
              >
                {busy ? 'Working...' : 'Allow guest'}
              </Button>
              <Button
                variant="danger"
                size="sm"
                disabled={disabled}
                onClick={() =>
                  runAction(async () => {
                    await client.executeOperation('pairing.clear-pending', {
                      input: { principal: item.device?.principal_id || item.id },
                    });
                  })
                }
              >
                Don&apos;t allow
              </Button>
            </>
          )}

          {item.kind === 'question' && (
            <Button variant="solid" size="sm" disabled={disabled} onClick={submitQuestion}>
              {busy ? 'Working...' : 'Send answer'}
            </Button>
          )}

          {item.kind === 'visitor' && (
            <>
              <Button
                variant="solid"
                size="sm"
                disabled={disabled || !replyText.trim()}
                onClick={() =>
                  runAction(async () => {
                    await client.executeOperation('handoff.reply', {
                      input: { session: item.visitor?.session_id || item.id, text: replyText.trim() },
                    });
                  })
                }
              >
                {busy ? 'Working...' : 'Send reply'}
              </Button>
              <Button
                variant="line"
                size="sm"
                disabled={disabled}
                onClick={() =>
                  runAction(async () => {
                    await client.executeOperation('handoff.release', {
                      input: { session: item.visitor?.session_id || item.id },
                    });
                  })
                }
              >
                Give back to Aura
              </Button>
            </>
          )}

          {item.kind === 'team_limit' && (
            <>
              <Button
                variant="solid"
                size="sm"
                disabled={disabled}
                onClick={() =>
                  runAction(async () => {
                    const usd = Math.max(0.1, Math.min(100, Number(limitUSD) || 10));
                    await client.executeOperation('staff.extend', {
                      input: {
                        group_id: item.team_limit?.group_id || item.id,
                        amount_micros: Math.round(usd * 1_000_000),
                      },
                    });
                  })
                }
              >
                {busy ? 'Working...' : 'Allow more'}
              </Button>
              <Button
                variant="line"
                size="sm"
                disabled={disabled}
                onClick={() =>
                  runAction(async () => {
                    await client.executeOperation('staff.finish', {
                      input: {
                        group_id: item.team_limit?.group_id || item.id,
                      },
                    });
                  })
                }
              >
                Finish with what is there
              </Button>
            </>
          )}

          {item.kind === 'workflow' && (
            <>
              <Button
                variant="solid"
                size="sm"
                disabled={disabled}
                onClick={() =>
                  runAction(async () => {
                    if (item.workflow?.proposal_id) {
                      await client.executeUnlockedOperation(
                        'workflow.proposal.approve',
                        { id: item.workflow.proposal_id },
                        { deviceId },
                      );
                    } else if (item.workflow?.run_id) {
                      await client.executeUnlockedOperation(
                        'workflow.approve',
                        {
                          run_id: item.workflow.run_id,
                          step: item.workflow.step_id,
                        },
                        { deviceId },
                      );
                    }
                  })
                }
              >
                {busy ? 'Working...' : item.workflow?.proposal_id ? 'Save routine' : 'Continue'}
              </Button>
              <Button
                variant="danger"
                size="sm"
                disabled={disabled}
                onClick={() =>
                  runAction(async () => {
                    if (item.workflow?.proposal_id) {
                      await client.executeOperation('workflow.proposal.reject', {
                        input: { id: item.workflow.proposal_id },
                      });
                    } else if (item.workflow?.run_id) {
                      await client.executeOperation('workflow.cancel', {
                        input: { run_id: item.workflow.run_id },
                      });
                    }
                  })
                }
              >
                {item.workflow?.proposal_id ? 'Discard' : 'Stop'}
              </Button>
            </>
          )}

          {item.kind === 'goal' && (
            <>
              <Button
                variant="solid"
                size="sm"
                disabled={disabled}
                onClick={() =>
                  runAction(async () => {
                    const goalId = item.goal?.goal_id || item.id;
                    if (item.goal?.status === 'paused_budget') {
                      const usd = Math.max(1, Number(goalBudgetUSD) || 10);
                      const editRes = await client.executeOperation('goals.edit', {
                        input: { id: goalId, budget_usd: usd.toFixed(2) },
                      });
                      const editData = (editRes.data || {}) as {
                        status?: string;
                        needs_approval?: boolean;
                      };
                      if (editData.status !== 'active' && !editData.needs_approval) {
                        await client.executeOperation('goals.resume', {
                          input: { id: goalId },
                        });
                      }
                    } else {
                      await client.executeUnlockedOperation(
                        'goals.approve',
                        {
                          id: goalId,
                          digest: item.goal?.plan_digest || '',
                        },
                        { deviceId },
                      );
                    }
                  })
                }
              >
                {busy
                  ? 'Working...'
                  : item.goal?.status === 'paused_budget'
                    ? 'Allow more'
                    : 'Approve plan'}
              </Button>
              <Button
                variant="danger"
                size="sm"
                disabled={disabled}
                onClick={() =>
                  runAction(async () => {
                    await client.executeUnlockedOperation(
                      'goals.cancel',
                      { id: item.goal?.goal_id || item.id },
                      { deviceId },
                    );
                  })
                }
              >
                Stop
              </Button>
            </>
          )}

          {item.kind === 'improvement' && (
            <>
              <Button
                variant="solid"
                size="sm"
                disabled={allowDisabled}
                onClick={() => {
                  if (item.token_id && item.unlock_required) {
                    return resolveCard('approve');
                  }
                  return runAction(async () => {
                    await client.executeUnlockedOperation(
                      'improve.decide',
                      {
                        id: item.improvement?.proposal_id || item.id,
                        decision: 'approve',
                      },
                      { deviceId },
                    );
                  });
                }}
              >
                {busy ? 'Working...' : 'Approve improvement'}
              </Button>
              <Button
                variant="danger"
                size="sm"
                disabled={disabled}
                onClick={() =>
                  runAction(async () => {
                    await client.executeUnlockedOperation(
                      'improve.decide',
                      {
                        id: item.improvement?.proposal_id || item.id,
                        decision: 'reject',
                      },
                      { deviceId },
                    );
                  })
                }
              >
                Dismiss
              </Button>
            </>
          )}

          {item.kind === 'unsure' && (
            <>
              <Button
                variant="solid"
                size="sm"
                disabled={disabled}
                onClick={() =>
                  runAction(async () => {
                    await client.unlockAndMarkInboxEffect(
                      item.unsure?.intent_id || item.id,
                      'succeeded',
                      { deviceId },
                    );
                  })
                }
              >
                {busy ? 'Working...' : 'Mark that it happened'}
              </Button>
              <Button
                variant="line"
                size="sm"
                disabled={disabled}
                onClick={() =>
                  runAction(async () => {
                    await client.unlockAndMarkInboxEffect(
                      item.unsure?.intent_id || item.id,
                      'failed',
                      { deviceId },
                    );
                  })
                }
              >
                Mark that it did not happen
              </Button>
            </>
          )}

          {item.kind === 'automation' && (
            <>
              {onAskAbout ? (
                <Button
                  variant="solid"
                  size="sm"
                  disabled={busy}
                  testId={`automation-fix-${item.automation?.job_id || item.id}`}
                  onClick={() =>
                    onAskAbout({
                      about: { automation: item.automation?.job_id || item.id },
                      title: item.title,
                      preview: item.summary,
                      outside: item.outside_content,
                    })
                  }
                >
                  Fix it with Aura
                </Button>
              ) : onOpenAutomation ? (
                <Button
                  variant="solid"
                  size="sm"
                  disabled={busy}
                  onClick={() => onOpenAutomation(item.automation?.job_id || item.id)}
                >
                  Open job
                </Button>
              ) : null}
              <Button
                variant="line"
                size="sm"
                disabled={disabled}
                onClick={() =>
                  runAction(async () => {
                    await client.executeOperation('cron.pause', {
                      input: { id: item.automation?.job_id || item.id },
                    });
                  })
                }
              >
                Pause it
              </Button>
            </>
          )}

          {item.kind === 'update' && (
            <>
              {item.update?.kind === 'changes_ready' && item.session_id && !item.session_missing && onOpenSession && (
                <Button variant="solid" size="sm" onClick={() => onOpenSession(item.session_id!)}>
                  See the changes
                </Button>
              )}
              {item.update?.kind === 'long_job' && item.session_id && !item.session_missing && onOpenSession && (
                <Button variant="solid" size="sm" onClick={() => onOpenSession(item.session_id!)}>
                  See result
                </Button>
              )}
              {onAskAbout && (
                <Button
                  variant={
                    (item.update?.kind === 'changes_ready' || item.update?.kind === 'long_job') &&
                    item.session_id &&
                    !item.session_missing &&
                    onOpenSession
                      ? 'line'
                      : 'solid'
                  }
                  size="sm"
                  testId={`update-ask-${item.id}`}
                  onClick={() =>
                    onAskAbout({
                      about: { inbox_update: item.id },
                      title: item.title,
                      preview: (item.update?.text || item.summary || item.title).trim(),
                      outside: item.outside_content,
                    })
                  }
                >
                  Ask about it
                </Button>
              )}
            </>
          )}

          {item.session_id &&
            !item.session_missing &&
            onOpenSession &&
            !(
              item.kind === 'update' &&
              (item.update?.kind === 'changes_ready' || item.update?.kind === 'long_job')
            ) && (
              <Button variant="ghost" size="sm" onClick={() => onOpenSession(item.session_id!)}>
                Open chat
              </Button>
            )}
        </div>
      )}

      {settled && (
        <div className="inbox-actions">
          {item.kind === 'update' &&
            item.update?.kind === 'changes_ready' &&
            item.session_id &&
            !item.session_missing &&
            onOpenSession && (
              <Button variant="solid" size="sm" onClick={() => onOpenSession(item.session_id!)}>
                See the changes
              </Button>
            )}
          {item.kind === 'update' &&
            item.update?.kind === 'long_job' &&
            item.session_id &&
            !item.session_missing &&
            onOpenSession && (
              <Button variant="solid" size="sm" onClick={() => onOpenSession(item.session_id!)}>
                See result
              </Button>
            )}
          {item.kind === 'update' && onAskAbout && (
            <Button
              variant={
                (item.update?.kind === 'changes_ready' || item.update?.kind === 'long_job') &&
                item.session_id &&
                !item.session_missing &&
                onOpenSession
                  ? 'line'
                  : 'solid'
              }
              size="sm"
              testId={`update-ask-${item.id}`}
              onClick={() =>
                onAskAbout({
                  about: { inbox_update: item.id },
                  title: item.title,
                  preview: (item.update?.text || item.summary || item.title).trim(),
                  outside: item.outside_content,
                })
              }
            >
              Ask about it
            </Button>
          )}
          {item.session_id &&
            !item.session_missing &&
            onOpenSession &&
            !(
              item.kind === 'update' &&
              (item.update?.kind === 'changes_ready' || item.update?.kind === 'long_job')
            ) && (
              <Button variant="ghost" size="sm" onClick={() => onOpenSession(item.session_id!)}>
                Open chat
              </Button>
            )}
          {item.rewind && onStartRewind && (
            <Button variant="line" size="sm" onClick={() => onStartRewind(item)}>
              Go back to before this
            </Button>
          )}
        </div>
      )}

      {item.technical && (
        <details className="inbox-technical">
          <summary className="inbox-technical-summary">Technical details</summary>
          <dl className="inbox-technical-grid">
            {item.technical.token_id && (
              <>
                <dt>Token</dt>
                <dd>{item.technical.token_id}</dd>
              </>
            )}
            {item.technical.tool_name && (
              <>
                <dt>Tool</dt>
                <dd>{item.technical.tool_name}</dd>
              </>
            )}
            {item.technical.effect_id && (
              <>
                <dt>Effect</dt>
                <dd>{item.technical.effect_id}</dd>
              </>
            )}
            {item.technical.digest && (
              <>
                <dt>Digest</dt>
                <dd>{item.technical.digest}</dd>
              </>
            )}
            {item.technical.session_id && (
              <>
                <dt>Session</dt>
                <dd>{item.technical.session_id}</dd>
              </>
            )}
            {item.technical.turn_id && (
              <>
                <dt>Turn</dt>
                <dd>{item.technical.turn_id}</dd>
              </>
            )}
            {item.technical.checkpoint_id && (
              <>
                <dt>Checkpoint</dt>
                <dd>{item.technical.checkpoint_id}</dd>
              </>
            )}
          </dl>
        </details>
      )}
    </article>
    </div>
  );
}
