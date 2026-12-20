import { useCallback, useEffect, useRef, useState } from 'react';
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
  GitBranchIcon,
  RefreshIcon,
  TerminalIcon,
} from '../../components/Icons';
import { CardSkeleton } from '../../components/PhaseProgress';

interface CommandCenterScreenProps {
  client: AuraWorkspaceClient;
  latestActivityFrame: HubFrame | null;
  onInspectWorktreeDiff?: (branch: string) => void;
}

export function CommandCenterScreen({
  client,
  latestActivityFrame,
  onInspectWorktreeDiff,
}: CommandCenterScreenProps) {
  const [kindFilter, setKindFilter] = useState<'all' | 'center' | 'staff' | 'child'>('all');
  const [runs, setRuns] = useState<ActivityRunItem[]>([]);
  const [staffClarifications, setStaffClarifications] = useState<StaffClarificationItem[]>([]);
  const [selectedRunKey, setSelectedRunKey] = useState<string>('');
  const [trace, setTrace] = useState<ActivityTraceResponse | null>(null);
  const [liveBoardMessages, setLiveBoardMessages] = useState<BoardMessage[]>([]);
  const [clarificationAnswers, setClarificationAnswers] = useState<Record<string, string>>({});
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);

  const loadRuns = useCallback(async () => {
    setError(null);
    try {
      const res = await client.listActivityRuns({ kind: kindFilter, includeTerminal: true, limit: 50 });
      setRuns(res.runs || []);
      setStaffClarifications(res.pending_staff_clarifications || []);
      setSelectedRunKey((curr) => curr || (res.runs.length > 0 ? `${res.runs[0].kind}:${res.runs[0].id}` : ''));
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to load live agent runs');
    } finally {
      setLoading(false);
    }
  }, [client, kindFilter]);

  useEffect(() => {
    void loadRuns();
  }, [loadRuns]);

  const selectedRun = runs.find((r) => `${r.kind}:${r.id}` === selectedRunKey) || runs[0] || null;
  const selectedRunIdRef = useRef<string>('');
  selectedRunIdRef.current = selectedRun?.id || '';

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

  if (loading) {
    return <CardSkeleton label="Loading live agents" />;
  }

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 18 }} data-testid="command-center-screen">
      <div className="card">
        <div className="card-header">
          <div>
            <h1 className="card-title">Command Center &amp; Live Agents</h1>
            <p className="card-subtitle">
              Real-time orchestration board for Command Center swarms, specialist staff, worker checklists, and git
              worktrees.
            </p>
          </div>
          <div className="row-actions">
            <div className="segmented" role="group" aria-label="Filter run kind">
              {(['all', 'center', 'staff', 'child'] as const).map((k) => (
                <button
                  key={k}
                  type="button"
                  className="segmented-btn"
                  aria-pressed={kindFilter === k}
                  onClick={() => setKindFilter(k)}
                >
                  {k.charAt(0).toUpperCase() + k.slice(1)}
                </button>
              ))}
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
                  <span className="mono field-hint">child:{item.child_id}</span>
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
                    Answer Staff
                  </button>
                </div>
              </div>
            ))}
          </div>
        )}

        {runs.length === 0 ? (
          <p className="card-subtitle">No active or recent agent runs recorded yet.</p>
        ) : (
          <div className="grid-2">
            {runs.map((run) => {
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
                          : run.state === 'failed'
                            ? 'badge-danger'
                            : 'badge-accent'
                      }`}
                    >
                      {run.state}
                    </span>
                  </div>

                  {run.focus && <div style={{ fontSize: 13 }}>{run.focus}</div>}

                  <div className="row-actions">
                    <span className="badge mono">{run.kind}</span>
                    <span className="badge mono">{run.tokens_used.toLocaleString()} tok</span>
                    {run.tainted && (
                      <span className="badge badge-danger">
                        <AlertTriangleIcon size={11} /> Tainted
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
              <p className="card-subtitle mono">
                {selectedRun.kind}/{selectedRun.id} · {selectedRun.state} · {selectedRun.tokens_used} tokens
              </p>
            </div>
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
          </div>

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

          {selectedRun.workers && selectedRun.workers.length > 0 && (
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
                      </tr>
                    ))}
                  </tbody>
                </table>
              </div>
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

          {liveBoardMessages.length > 0 && (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 6 }}>
              <strong style={{ fontSize: 13.5 }}>Specialist Staff &amp; Board Transcript</strong>
              <div className="diff-list">
                {liveBoardMessages.map((msg) => (
                  <div key={`${msg.run_id}-${msg.seq}`} className="diff-row">
                    <div className="row-actions">
                      <span className="badge badge-accent">{msg.sender_name}</span>
                      <span className="mono field-hint">{msg.sender_role}</span>
                      {msg.tainted && <span className="badge badge-danger">Tainted</span>}
                    </div>
                    <div>{msg.body}</div>
                  </div>
                ))}
              </div>
            </div>
          )}

          {trace && trace.events.length > 0 && (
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
          )}
        </div>
      )}
    </div>
  );
}
