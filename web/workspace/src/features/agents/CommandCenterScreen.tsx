import { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import type { AuraWorkspaceClient } from '../../api/client';
import type {
  ActivityRunItem,
  ActivityTraceResponse,
  BoardMessage,
  HubFrame,
  StaffClarificationItem,
} from '../../api/types';
import {
  ActivityIcon,
  AlertTriangleIcon,
  CheckCircleIcon,
  CopyIcon,
  GitBranchIcon,
  MessageSquareIcon,
  RefreshIcon,
  TerminalIcon,
} from '../../components/Icons';
import { CardSkeleton } from '../../components/PhaseProgress';

export type LiveAgentKindId = 'all' | 'staff' | 'command';
export type LiveAgentApiKind = 'all' | 'staff' | 'center';

export const LIVE_AGENT_KINDS: ReadonlyArray<{
  id: LiveAgentKindId;
  apiKind: LiveAgentApiKind;
  label: string;
}> = [
  { id: 'all', apiKind: 'all', label: 'All' },
  { id: 'staff', apiKind: 'staff', label: 'Delegated' },
  { id: 'command', apiKind: 'center', label: 'Command Runs' },
];

type DetailTab = 'timeline' | 'workers' | 'board' | 'output';
type MergeStrategy = 'squash' | 'merge' | 'ff' | 'cherry-pick';

const TERMINAL_STATES = new Set(['succeeded', 'completed', 'failed', 'cancelled', 'canceled', 'deadline', 'timeout']);

function isTerminalState(state: string): boolean {
  return TERMINAL_STATES.has((state || '').toLowerCase());
}

function isFailureState(state: string): boolean {
  const s = (state || '').toLowerCase();
  return s === 'failed' || s === 'cancelled' || s === 'canceled' || s === 'deadline' || s === 'timeout';
}

function formatRunKindLabel(kind: string): string {
  switch ((kind || '').toLowerCase()) {
    case 'center':
    case 'command':
      return 'Command Run';
    case 'staff':
    case 'child':
    case 'subagent':
      return 'Delegated';
    case 'worker':
      return 'Worker';
    default:
      return kind || 'Agent';
  }
}

interface CommandCenterScreenProps {
  client: AuraWorkspaceClient;
  latestActivityFrame: HubFrame | null;
  activeSessionId?: string;
  deviceId?: string;
  onInspectWorktreeDiff?: (branch: string) => void;
  onOpenParentSession?: (sessionId: string) => void;
  onRetryRunInChat?: (prompt: string, sessionId?: string) => void;
}

export function CommandCenterScreen({
  client,
  latestActivityFrame,
  activeSessionId,
  deviceId,
  onInspectWorktreeDiff,
  onOpenParentSession,
  onRetryRunInChat,
}: CommandCenterScreenProps) {
  const [scopeFilter, setScopeFilter] = useState<'all' | 'session'>('all');
  const [kindFilter, setKindFilter] = useState<LiveAgentApiKind>('all');
  const [activeOnly, setActiveOnly] = useState(false);
  const [detailTab, setDetailTab] = useState<DetailTab>('timeline');
  const [runs, setRuns] = useState<ActivityRunItem[]>([]);
  const [staffClarifications, setStaffClarifications] = useState<StaffClarificationItem[]>([]);
  const [selectedRunKey, setSelectedRunKey] = useState<string>('');
  const [trace, setTrace] = useState<ActivityTraceResponse | null>(null);
  const [liveBoardMessages, setLiveBoardMessages] = useState<BoardMessage[]>([]);
  const [clarificationAnswers, setClarificationAnswers] = useState<Record<string, string>>({});
  const [steerMessage, setSteerMessage] = useState('');
  const [steerTarget, setSteerTarget] = useState('');
  const [steerInterrupt, setSteerInterrupt] = useState(false);
  const [mergeStrategy, setMergeStrategy] = useState<MergeStrategy>('squash');
  const [copiedDiag, setCopiedDiag] = useState(false);
  const [busyAction, setBusyAction] = useState<string | null>(null);
  const [notice, setNotice] = useState<{ kind: 'success' | 'danger'; text: string } | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const copyTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  useEffect(() => {
    return () => {
      if (copyTimerRef.current) {
        clearTimeout(copyTimerRef.current);
      }
    };
  }, []);

  const loadRuns = useCallback(async () => {
    setError(null);
    try {
      const res = await client.listActivityRuns({
        kind: kindFilter,
        sessionId: scopeFilter === 'session' && activeSessionId ? activeSessionId : undefined,
        includeTerminal: !activeOnly,
        limit: 50,
      });
      setRuns(res.runs || []);
      setStaffClarifications(res.pending_staff_clarifications || []);
      setSelectedRunKey((curr) => {
        if (curr && (res.runs || []).some((r) => `${r.kind}:${r.id}` === curr)) return curr;
        return res.runs.length > 0 ? `${res.runs[0].kind}:${res.runs[0].id}` : '';
      });
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to load live agent runs');
    } finally {
      setLoading(false);
    }
  }, [client, kindFilter, scopeFilter, activeSessionId, activeOnly]);

  useEffect(() => {
    void loadRuns();
  }, [loadRuns]);

  const visibleRuns = useMemo(
    () => (activeOnly ? runs.filter((r) => !isTerminalState(r.state)) : runs),
    [runs, activeOnly],
  );

  const selectedRun =
    visibleRuns.find((r) => `${r.kind}:${r.id}` === selectedRunKey) || visibleRuns[0] || null;
  const selectedRunIdRef = useRef<string>('');
  selectedRunIdRef.current = selectedRun?.id || '';

  // A draft belongs to one run. Cleared while rendering: an effect would run after
  // the box is on screen and could wipe what was just typed into it.
  const steerRunKey = selectedRun ? `${selectedRun.kind}:${selectedRun.id}` : '';
  const [steerDraftRunKey, setSteerDraftRunKey] = useState(steerRunKey);
  if (steerRunKey !== steerDraftRunKey) {
    setSteerDraftRunKey(steerRunKey);
    setSteerInterrupt(false);
    setSteerMessage('');
    setSteerTarget('');
  }

  useEffect(() => {
    if (!selectedRun) {
      setTrace(null);
      setLiveBoardMessages([]);
      return;
    }
    let cancelled = false;
    void client
      .getActivityTrace(selectedRun.kind, selectedRun.id, 100)
      .then((res) => {
        if (!cancelled) {
          setTrace(res);
          setLiveBoardMessages(res.board_messages || []);
        }
      })
      .catch(() => {
        if (!cancelled) setTrace(null);
      });
    return () => {
      cancelled = true;
    };
  }, [client, selectedRun?.kind, selectedRun?.id]);

  useEffect(() => {
    if (!latestActivityFrame || latestActivityFrame.stream !== 'activity') return;
    const payload = (latestActivityFrame.payload || {}) as Record<string, unknown>;
    if (latestActivityFrame.type === 'activity.child.updated') {
      const id = String(payload.id || payload.child_id || '');
      if (!id) return;
      setRuns((prev) => {
        const idx = prev.findIndex((r) => r.id === id);
        if (idx >= 0) {
          const next = [...prev];
          next[idx] = { ...next[idx], ...(payload as Partial<ActivityRunItem>) };
          return next;
        }
        return [
          {
            kind: String(payload.kind || 'child'),
            id,
            parent_session_id: payload.parent_session_id ? String(payload.parent_session_id) : undefined,
            title: String(payload.title || payload.name || id),
            state: String(payload.state || 'running'),
            focus: payload.focus ? String(payload.focus) : undefined,
            background: Boolean(payload.background),
            tokens_used: Number(payload.tokens_used || 0),
            cost_micros: Number(payload.cost_micros || 0),
            tainted: Boolean(payload.tainted),
            created_at: String(payload.created_at || new Date().toISOString()),
            updated_at: String(payload.updated_at || new Date().toISOString()),
          },
          ...prev,
        ];
      });
    } else if (latestActivityFrame.type === 'activity.center.snapshot') {
      const runId = String(payload.run_id || payload.id || '');
      if (!runId) return;
      setRuns((prev) => {
        const idx = prev.findIndex((r) => r.id === runId);
        const updated: ActivityRunItem = {
          ...(idx >= 0 ? prev[idx] : ({} as ActivityRunItem)),
          kind: 'center',
          id: runId,
          title: String(payload.title || (idx >= 0 ? prev[idx].title : runId)),
          state: String(payload.state || 'running'),
          focus: payload.focus ? String(payload.focus) : undefined,
          background: true,
          tokens_used: Number(payload.tokens_used || 0),
          cost_micros: Number(payload.cost_micros || 0),
          tainted: Boolean(payload.tainted),
          steps: Array.isArray(payload.steps) ? (payload.steps as ActivityRunItem['steps']) : idx >= 0 ? prev[idx].steps : undefined,
          workers: Array.isArray(payload.workers) ? (payload.workers as ActivityRunItem['workers']) : idx >= 0 ? prev[idx].workers : undefined,
          created_at: idx >= 0 ? prev[idx].created_at : new Date().toISOString(),
          updated_at: String(payload.updated_at || new Date().toISOString()),
        };
        if (idx >= 0) {
          const next = [...prev];
          next[idx] = updated;
          return next;
        }
        return [updated, ...prev];
      });
    } else if (latestActivityFrame.type === 'activity.center.message') {
      const msg = payload as unknown as BoardMessage;
      if (msg && msg.body && selectedRunIdRef.current && msg.run_id === selectedRunIdRef.current) {
        setLiveBoardMessages((prev) => {
          if (prev.some((m) => m.run_id === msg.run_id && m.seq === msg.seq)) return prev;
          return [...prev, msg];
        });
      }
    } else if (latestActivityFrame.type === 'activity.staff.clarification') {
      const item = payload as unknown as StaffClarificationItem;
      if (item && item.token_id) {
        setStaffClarifications((prev) => {
          if (item.state && item.state !== 'pending') {
            return prev.filter((c) => c.token_id !== item.token_id);
          }
          const idx = prev.findIndex((c) => c.token_id === item.token_id);
          if (idx >= 0) {
            const next = [...prev];
            next[idx] = item;
            return next;
          }
          return [item, ...prev];
        });
      }
    }
  }, [latestActivityFrame]);

  const handleAnswerStaff = async (item: StaffClarificationItem) => {
    const answer = (clarificationAnswers[item.token_id] || '').trim();
    if (!answer) return;
    setError(null);
    try {
      await client.answerClarification(item.token_id, { status: 'free_text', free_text: answer });
      setStaffClarifications((prev) => prev.filter((c) => c.token_id !== item.token_id));
      setClarificationAnswers((prev) => ({ ...prev, [item.token_id]: '' }));
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to answer specialist clarification');
    }
  };

  const handleSteerRun = async () => {
    if (!selectedRun || !steerMessage.trim()) return;
    setNotice(null);
    setBusyAction('steer');
    try {
      if (selectedRun.kind === 'center') {
        await client.executeOperation('center.steer', {
          input: {
            run_id: selectedRun.id,
            message: steerMessage.trim(),
            ...(steerTarget ? { target: steerTarget } : {}),
          },
        });
        setSteerMessage('');
        setNotice({
          kind: 'success',
          text: steerTarget ? `Sent steering guidance to ${steerTarget}.` : 'Sent steering guidance to run.',
        });
      } else {
        await client.executeOperation('staff.message', {
          input: {
            child_id: selectedRun.id,
            message: steerMessage.trim(),
            interrupt: steerInterrupt,
            background: true,
          },
          session_id: selectedRun.parent_session_id || undefined,
        });
        setSteerMessage('');
        setNotice({
          kind: 'success',
          text: steerInterrupt
            ? 'Interrupted and sent steering guidance to delegated persona.'
            : 'Sent follow-up guidance to delegated persona.',
        });
      }
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to steer run.' });
    } finally {
      setBusyAction(null);
    }
  };

  const handleCancelRun = async (run: ActivityRunItem, workerName?: string) => {
    setNotice(null);
    setBusyAction(workerName ? `cancel:${workerName}` : `cancel:${run.id}`);
    try {
      if (run.kind === 'center') {
        await client.executeOperation('center.cancel', {
          input: { run_id: run.id, ...(workerName ? { worker: workerName } : {}) },
        });
      } else {
        await client.executeOperation('children.cancel', {
          input: { id: run.id },
        });
      }
      setNotice({
        kind: 'success',
        text: workerName ? `Cancelled worker ${workerName}.` : `Cancelled ${run.title || run.name || run.id}.`,
      });
      await loadRuns();
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to cancel run.' });
    } finally {
      setBusyAction(null);
    }
  };

  const handleMergeWorktree = async (childId: string) => {
    setNotice(null);
    setBusyAction(`merge:${childId}`);
    try {
      await client.executeUnlockedOperation(
        'children.merge',
        { id: childId, strategy: mergeStrategy, cleanup: true },
        { deviceId },
      );
      setNotice({ kind: 'success', text: `Merged worktree using ${mergeStrategy} strategy.` });
      await loadRuns();
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to merge worktree.' });
    } finally {
      setBusyAction(null);
    }
  };

  const handleDiscardWorktree = async (childId: string, force: boolean) => {
    setNotice(null);
    setBusyAction(`discard:${childId}`);
    try {
      await client.executeUnlockedOperation('children.discard', { id: childId, force }, { deviceId });
      setNotice({ kind: 'success', text: 'Worktree discarded and cleaned up.' });
      await loadRuns();
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to discard worktree.' });
    } finally {
      setBusyAction(null);
    }
  };

  const handleCopyDiagnostics = async (run: ActivityRunItem) => {
    if (typeof navigator === 'undefined' || !navigator.clipboard?.writeText) return;
    const payload = JSON.stringify(
      {
        kind: run.kind,
        id: run.id,
        title: run.title || run.name,
        state: run.state,
        tokens_used: run.tokens_used,
        parent_session_id: run.parent_session_id,
        worktree: run.worktree_summary,
        trace_events: trace?.events?.slice(-10) || [],
      },
      null,
      2,
    );
    try {
      await navigator.clipboard.writeText(payload);
      setCopiedDiag(true);
      if (copyTimerRef.current) clearTimeout(copyTimerRef.current);
      copyTimerRef.current = setTimeout(() => setCopiedDiag(false), 1800);
    } catch {
      setNotice({ kind: 'danger', text: 'Clipboard access unavailable in this browser.' });
    }
  };

  if (loading) {
    return <CardSkeleton label="Loading live agents" />;
  }

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 18 }} data-testid="command-center-screen">
      <div className="card">
        <div className="card-header">
          <div>
            <h1 className="card-title">Live Agents</h1>
            <p className="card-subtitle">
              Track active delegated personas, Command Runs, checklists, and git worktrees in real time.
            </p>
          </div>
          <div className="row-actions" style={{ flexWrap: 'wrap' }}>
            {activeSessionId && (
              <div className="segmented" role="group" aria-label="Filter run scope">
                <button
                  type="button"
                  className="segmented-btn"
                  aria-pressed={scopeFilter === 'session'}
                  onClick={() => setScopeFilter('session')}
                >
                  This Chat
                </button>
                <button
                  type="button"
                  className="segmented-btn"
                  aria-pressed={scopeFilter === 'all'}
                  onClick={() => setScopeFilter('all')}
                >
                  All Chats
                </button>
              </div>
            )}
            <div className="segmented" role="group" aria-label="Filter run kind">
              {LIVE_AGENT_KINDS.map((k) => (
                <button
                  key={k.id}
                  type="button"
                  className="segmented-btn"
                  aria-pressed={kindFilter === k.apiKind}
                  onClick={() => setKindFilter(k.apiKind)}
                  data-testid={`live-agents-kind-${k.id}`}
                >
                  {k.label}
                </button>
              ))}
            </div>
            <div className="segmented" role="group" aria-label="Filter run status">
              <button
                type="button"
                className="segmented-btn"
                aria-pressed={!activeOnly}
                onClick={() => setActiveOnly(false)}
              >
                All Runs
              </button>
              <button
                type="button"
                className="segmented-btn"
                aria-pressed={activeOnly}
                onClick={() => setActiveOnly(true)}
              >
                Active Only
              </button>
            </div>
            <button type="button" className="btn btn-sm" onClick={() => void loadRuns()}>
              <RefreshIcon size={15} />
              <span>Refresh</span>
            </button>
          </div>
        </div>

        {error && (
          <div className="banner banner-danger" role="alert">
            <span>{error}</span>
          </div>
        )}

        {notice && (
          <div className={`banner ${notice.kind === 'danger' ? 'banner-danger' : 'banner-success'}`} role="status">
            <span>{notice.text}</span>
            <button type="button" className="btn btn-ghost btn-sm" onClick={() => setNotice(null)}>
              Dismiss
            </button>
          </div>
        )}

        {staffClarifications.length > 0 && (
          <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
            <strong style={{ fontSize: 13.5 }}>Pending Specialist Clarifications ({staffClarifications.length})</strong>
            {staffClarifications.map((item) => (
              <div
                key={item.token_id}
                className="trusted-approval-card"
                data-testid={`staff-clarification-${item.token_id}`}
              >
                <div className="row-actions">
                  <span className="badge badge-warn">{item.specialist_name || item.specialist_id}</span>
                </div>
                <div style={{ fontWeight: 600 }}>{item.question}</div>
                {item.context_summary && <div className="field-hint">{item.context_summary}</div>}
                <div className="row-actions">
                  <input
                    className="input input-sm"
                    aria-label={`Answer for ${item.specialist_name}`}
                    placeholder="Type answer for specialist..."
                    value={clarificationAnswers[item.token_id] || ''}
                    onChange={(e) =>
                      setClarificationAnswers((prev) => ({ ...prev, [item.token_id]: e.target.value }))
                    }
                  />
                  <button
                    type="button"
                    className="btn btn-primary btn-sm"
                    onClick={() => void handleAnswerStaff(item)}
                  >
                    Answer Clarification
                  </button>
                </div>
              </div>
            ))}
          </div>
        )}

        {visibleRuns.length === 0 ? (
          <div style={{ padding: '20px 8px', textAlign: 'center' }}>
            <p className="card-subtitle">
              {activeOnly
                ? 'No agents are actively running right now. Switch to "All Runs" to review recent completed work.'
                : 'No active or recent agent runs recorded yet. Ask Aura to delegate a multi-step task to see live progress here.'}
            </p>
          </div>
        ) : (
          <div className="grid-2">
            {visibleRuns.map((run) => {
              const key = `${run.kind}:${run.id}`;
              const isSelected = selectedRun && `${selectedRun.kind}:${selectedRun.id}` === key;
              return (
                <div
                  key={key}
                  className="card card-compact"
                  style={{
                    borderColor: isSelected ? 'var(--accent-bg)' : undefined,
                    cursor: 'pointer',
                  }}
                  onClick={() => setSelectedRunKey(key)}
                  data-testid={`activity-run-${run.id}`}
                >
                  <div className="card-header">
                    <div className="row-actions">
                      <ActivityIcon size={15} />
                      <strong>{run.title || run.name || run.id}</strong>
                    </div>
                    <span
                      className={`badge ${
                        run.state === 'succeeded'
                          ? 'badge-success'
                          : isFailureState(run.state)
                            ? 'badge-danger'
                            : 'badge-accent'
                      }`}
                    >
                      {run.state}
                    </span>
                  </div>

                  {run.focus && <div style={{ fontSize: 13 }}>{run.focus}</div>}

                  <div className="row-actions">
                    <span className="badge">{formatRunKindLabel(run.kind)}</span>
                    <span className="badge mono">{run.tokens_used.toLocaleString()} tok</span>
                    {run.tainted && (
                      <span className="badge badge-warn">
                        <AlertTriangleIcon size={11} /> External content
                      </span>
                    )}
                    {run.worktree_summary && (
                      <span className="badge badge-node mono">
                        <GitBranchIcon size={11} /> {run.worktree_summary.branch} (+{run.worktree_summary.commits_ahead}
                        {run.worktree_summary.dirty ? ', dirty' : ''})
                      </span>
                    )}
                  </div>
                </div>
              );
            })}
          </div>
        )}
      </div>

      {selectedRun && (
        <div className="card" data-testid="activity-run-detail">
          <div className="card-header">
            <div>
              <h2 className="card-title">{selectedRun.title || selectedRun.name || selectedRun.id}</h2>
              <p className="card-subtitle">
                {formatRunKindLabel(selectedRun.kind)} · {selectedRun.state} · {selectedRun.tokens_used.toLocaleString()} tokens
              </p>
            </div>
            <div className="row-actions" style={{ flexWrap: 'wrap' }}>
              {selectedRun.parent_session_id && onOpenParentSession && (
                <button
                  type="button"
                  className="btn btn-sm"
                  onClick={() => onOpenParentSession(selectedRun.parent_session_id!)}
                  data-testid="open-parent-session-btn"
                >
                  <MessageSquareIcon size={14} />
                  <span>Open Parent Session</span>
                </button>
              )}
              {selectedRun.worktree_summary && onInspectWorktreeDiff && (
                <button
                  type="button"
                  className="btn btn-sm"
                  onClick={() => onInspectWorktreeDiff(selectedRun.worktree_summary!.branch)}
                >
                  <GitBranchIcon size={14} />
                  <span>Inspect Worktree Diff</span>
                </button>
              )}
              {!isTerminalState(selectedRun.state) && (
                <button
                  type="button"
                  className="btn btn-danger btn-sm"
                  disabled={busyAction !== null}
                  onClick={() => void handleCancelRun(selectedRun)}
                  data-testid="cancel-run-btn"
                >
                  Cancel Run
                </button>
              )}
              {isFailureState(selectedRun.state) && onRetryRunInChat && (
                <button
                  type="button"
                  className="btn btn-primary btn-sm"
                  onClick={() =>
                    onRetryRunInChat(
                      `Retry the task "${selectedRun.title || selectedRun.name || selectedRun.id}" with careful recovery.`,
                      selectedRun.parent_session_id,
                    )
                  }
                  data-testid="retry-run-btn"
                >
                  Retry
                </button>
              )}
              <button
                type="button"
                className="btn btn-sm"
                onClick={() => void handleCopyDiagnostics(selectedRun)}
                data-testid="copy-run-diagnostics-btn"
              >
                <CopyIcon size={14} />
                <span>{copiedDiag ? 'Copied' : 'Copy Diagnostics'}</span>
              </button>
            </div>
          </div>

          {(selectedRun.kind === 'center' || selectedRun.kind === 'staff' || selectedRun.kind === 'child') &&
            !isTerminalState(selectedRun.state) && (
            <div className="row-actions" style={{ flexWrap: 'wrap' }} data-testid="steer-run-bar">
              {selectedRun.kind === 'center' && selectedRun.workers && selectedRun.workers.length > 0 && (
                <select
                  className="select select-sm"
                  aria-label="Steer target worker"
                  value={steerTarget}
                  onChange={(e) => setSteerTarget(e.target.value)}
                >
                  <option value="">All workers (coordinator)</option>
                  {selectedRun.workers.map((w) => (
                    <option key={w.child_id} value={w.name}>
                      {w.name} ({w.role})
                    </option>
                  ))}
                </select>
              )}
              {selectedRun.kind !== 'center' && (
                <div className="segmented" role="radiogroup" aria-label="Follow-up delivery mode">
                  <button
                    type="button"
                    role="radio"
                    aria-checked={!steerInterrupt}
                    className="segmented-btn"
                    onClick={() => setSteerInterrupt(false)}
                    data-testid="steer-mode-queue"
                  >
                    Queue
                  </button>
                  <button
                    type="button"
                    role="radio"
                    aria-checked={steerInterrupt}
                    className="segmented-btn"
                    onClick={() => setSteerInterrupt(true)}
                    data-testid="steer-mode-interrupt"
                  >
                    Interrupt
                  </button>
                </div>
              )}
              <input
                className="input input-sm"
                aria-label="Steer run guidance"
                placeholder={
                  selectedRun.kind === 'center'
                    ? 'Send live steering guidance to this run...'
                    : 'Send follow-up or steering guidance to this persona...'
                }
                value={steerMessage}
                onChange={(e) => setSteerMessage(e.target.value)}
                data-testid="steer-run-input"
              />
              <button
                type="button"
                className={`btn btn-sm ${selectedRun.kind !== 'center' && steerInterrupt ? 'btn-danger' : 'btn-primary'}`}
                disabled={busyAction !== null || !steerMessage.trim()}
                onClick={() => void handleSteerRun()}
                data-testid="steer-run-btn"
              >
                {selectedRun.kind === 'center'
                  ? 'Steer'
                  : steerInterrupt
                    ? 'Interrupt & Steer'
                    : 'Send Follow-up'}
              </button>
            </div>
          )}

          {selectedRun.worktree_summary && isTerminalState(selectedRun.state) && (
            <div className="banner" role="region" aria-label="Harvest worktree" data-testid="worktree-harvest-bar">
              <div className="row-actions" style={{ flexWrap: 'wrap', width: '100%', justifyContent: 'space-between' }}>
                <span>
                  Worktree <code className="mono">{selectedRun.worktree_summary.branch}</code> (+
                  {selectedRun.worktree_summary.commits_ahead} commits
                  {selectedRun.worktree_summary.dirty ? ', uncommitted edits' : ''})
                </span>
                <div className="row-actions">
                  <select
                    className="select select-sm"
                    aria-label="Merge strategy"
                    value={mergeStrategy}
                    onChange={(e) => setMergeStrategy(e.target.value as MergeStrategy)}
                    data-testid="worktree-merge-strategy"
                  >
                    <option value="squash">Squash</option>
                    <option value="merge">Merge</option>
                    <option value="ff">Fast-Forward</option>
                    <option value="cherry-pick">Cherry-pick</option>
                  </select>
                  <button
                    type="button"
                    className="btn btn-primary btn-sm"
                    disabled={busyAction !== null}
                    onClick={() => void handleMergeWorktree(selectedRun.id)}
                    data-testid="worktree-merge-btn"
                  >
                    Merge Worktree
                  </button>
                  <button
                    type="button"
                    className="btn btn-danger btn-sm"
                    disabled={busyAction !== null}
                    onClick={() =>
                      void handleDiscardWorktree(
                        selectedRun.id,
                        Boolean(selectedRun.worktree_summary?.dirty || (selectedRun.worktree_summary?.commits_ahead || 0) > 0),
                      )
                    }
                    data-testid="worktree-discard-btn"
                  >
                    Discard
                  </button>
                </div>
              </div>
            </div>
          )}

          <div className="segmented" role="tablist" aria-label="Run detail views">
            {(['timeline', 'workers', 'board', 'output'] as const).map((t) => (
              <button
                key={t}
                type="button"
                role="tab"
                className="segmented-btn"
                aria-selected={detailTab === t}
                onClick={() => setDetailTab(t)}
              >
                {t === 'timeline'
                  ? 'Timeline'
                  : t === 'workers'
                    ? `Workers${selectedRun.workers?.length ? ` (${selectedRun.workers.length})` : ''}`
                    : t === 'board'
                      ? `Board${liveBoardMessages.length ? ` (${liveBoardMessages.length})` : ''}`
                      : 'Output'}
              </button>
            ))}
          </div>

          {detailTab === 'timeline' && (
            <>
              {selectedRun.steps && selectedRun.steps.length > 0 && (
                <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
                  <strong style={{ fontSize: 13.5 }}>Worker Checklist</strong>
                  {selectedRun.steps.map((step) => (
                    <div key={`${step.position}-${step.title}`} className="row-actions" style={{ fontSize: 13 }}>
                      <span
                        className={`badge ${
                          step.status === 'done'
                            ? 'badge-success'
                            : step.status === 'failed'
                              ? 'badge-danger'
                              : step.status === 'in_progress'
                                ? 'badge-accent'
                                : ''
                        }`}
                      >
                        {step.status === 'done' && <CheckCircleIcon size={11} />}
                        {step.status}
                      </span>
                      <span>{step.title}</span>
                      {step.owner_worker && <span className="mono field-hint">({step.owner_worker})</span>}
                    </div>
                  ))}
                </div>
              )}

              {selectedRun.verification && (
                <div className="card card-compact" style={{ background: 'var(--bg-subtle)' }}>
                  <div className="row-actions">
                    <strong>Verification Round #{selectedRun.verification.round}</strong>
                    <span className="badge badge-accent">{selectedRun.verification.status}</span>
                  </div>
                  <div style={{ fontSize: 13 }}>{selectedRun.verification.summary}</div>
                  {(selectedRun.verification.findings || []).map((f, i) => (
                    <div key={i} className="row-actions" style={{ fontSize: 12.5 }}>
                      <span className="badge badge-danger mono">{f.severity}</span>
                      <span>{f.issue}</span>
                    </div>
                  ))}
                </div>
              )}

              {trace && Array.isArray(trace.events) && trace.events.length > 0 ? (
                <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
                  <strong style={{ fontSize: 13.5 }}>Tool Trace ({trace.events.length})</strong>
                  <div className="diff-list">
                    {trace.events.map((ev) => (
                      <div key={ev.sequence} className="diff-row">
                        <div className="row-actions">
                          <TerminalIcon size={13} />
                          <span className="mono" style={{ fontWeight: 600 }}>
                            #{ev.sequence} {ev.tool_name || ev.kind}
                          </span>
                          {ev.phase && <span className="badge">{ev.phase}</span>}
                          {ev.is_error && <span className="badge badge-danger">Error</span>}
                        </div>
                        <div style={{ fontSize: 12.5 }}>{ev.summary}</div>
                      </div>
                    ))}
                  </div>
                </div>
              ) : (
                !selectedRun.steps?.length && <p className="card-subtitle">No timeline events recorded for this run yet.</p>
              )}
            </>
          )}

          {detailTab === 'workers' && (
            selectedRun.workers && selectedRun.workers.length > 0 ? (
              <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
                <strong style={{ fontSize: 13.5 }}>Workers ({selectedRun.workers.length})</strong>
                <div className="table-wrap">
                  <table className="table">
                    <thead>
                      <tr>
                        <th>Worker</th>
                        <th>Role</th>
                        <th>State</th>
                        <th>Worktree</th>
                        <th>Tokens</th>
                        <th>Actions</th>
                      </tr>
                    </thead>
                    <tbody>
                      {selectedRun.workers.map((w) => (
                        <tr key={w.child_id}>
                          <td className="mono">{w.name}</td>
                          <td>{w.role}</td>
                          <td>
                            <span className="badge">{w.state}</span>
                          </td>
                          <td className="mono">{w.worktree_branch || '—'}</td>
                          <td className="mono">{w.tokens_used}</td>
                          <td>
                            <div className="row-actions">
                              {!isTerminalState(w.state) && (
                                <button
                                  type="button"
                                  className="btn btn-danger btn-sm"
                                  disabled={busyAction !== null}
                                  onClick={() => void handleCancelRun(selectedRun, w.name)}
                                >
                                  Cancel
                                </button>
                              )}
                              {w.worktree_branch && onInspectWorktreeDiff && (
                                <button
                                  type="button"
                                  className="btn btn-sm"
                                  onClick={() => onInspectWorktreeDiff(w.worktree_branch!)}
                                >
                                  Diff
                                </button>
                              )}
                            </div>
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              </div>
            ) : (
              <p className="card-subtitle">This run does not have separate sub-workers.</p>
            )
          )}

          {detailTab === 'board' && (
            liveBoardMessages.length > 0 ? (
              <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
                <strong style={{ fontSize: 13.5 }}>Specialist Staff &amp; Board Transcript</strong>
                <div className="diff-list">
                  {liveBoardMessages.map((msg) => (
                    <div key={`${msg.run_id}-${msg.seq}`} className="diff-row">
                      <div className="row-actions">
                        <span className="badge badge-accent">{msg.sender_name}</span>
                        <span className="mono field-hint">{msg.sender_role}</span>
                        {msg.tainted && <span className="badge badge-warn">External content</span>}
                      </div>
                      <div>{msg.body}</div>
                    </div>
                  ))}
                </div>
              </div>
            ) : (
              <p className="card-subtitle">No board messages posted for this run yet.</p>
            )
          )}

          {detailTab === 'output' && (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 8 }}>
              {selectedRun.focus && <p style={{ margin: 0, fontSize: 13.5 }}>{selectedRun.focus}</p>}
              {selectedRun.verification?.summary && (
                <div className="card card-compact" style={{ background: 'var(--bg-subtle)' }}>
                  <strong>Verification Summary</strong>
                  <p style={{ margin: '4px 0 0', fontSize: 13 }}>{selectedRun.verification.summary}</p>
                </div>
              )}
              {trace && trace.events.length > 0 && (
                <div className="field-hint">
                  Latest event: {trace.events[trace.events.length - 1]?.summary || 'Completed'}
                </div>
              )}
            </div>
          )}
        </div>
      )}
    </div>
  );
}
