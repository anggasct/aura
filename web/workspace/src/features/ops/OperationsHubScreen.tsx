import { useEffect, useState } from 'react';
import type { AuraWorkspaceClient } from '../../api/client';
import type { ApprovalCard, ClarificationItem, WebMeResponse } from '../../api/types';
import {
  AlertTriangleIcon,
  ClockBellIcon,
  FingerprintIcon,
  GlobeIcon,
  InboxIcon,
  ServerNodeIcon,
  ShieldAlertIcon,
} from '../../components/Icons';
import { TrustedApprovalOverlay } from '../../components/TrustedApprovalOverlay';

export type OpsTab = 'inbox' | 'reviewer' | 'schedules' | 'goals' | 'mesh' | 'panic';

interface OperationsHubScreenProps {
  client: AuraWorkspaceClient;
  me: WebMeResponse;
  initialTab?: OpsTab;
  approvals: ApprovalCard[];
  clarifications: ClarificationItem[];
  activeSessionId: string;
  onResolveApproval: (
    card: ApprovalCard,
    action: 'approve' | 'deny' | 'allow_standing' | 'allow_scoped',
  ) => Promise<void>;
  onAnswerClarification: (item: ClarificationItem, freeText: string, selectedOption?: string) => Promise<void>;
  onDesktopPanic: (sessionId: string) => Promise<void>;
}

export function OperationsHubScreen({
  client,
  me,
  initialTab = 'inbox',
  approvals,
  clarifications,
  activeSessionId,
  onResolveApproval,
  onAnswerClarification,
  onDesktopPanic,
}: OperationsHubScreenProps) {
  const [tab, setTab] = useState<OpsTab>(initialTab);
  const [reviewerPaused, setReviewerPaused] = useState(false);
  const [undoRuleId, setUndoRuleId] = useState('');
  const [schedulesLines, setSchedulesLines] = useState<string[]>([]);
  const [goalsLines, setGoalsLines] = useState<string[]>([]);
  const [nodeCaps, setNodeCaps] = useState<Array<{ capability_id?: string; id?: string; owner_enabled?: boolean }>>([]);
  const [panicSessionId, setPanicSessionId] = useState(activeSessionId || 'desktop_active');
  const [notice, setNotice] = useState<{ kind: 'success' | 'danger'; text: string } | null>(null);

  useEffect(() => {
    setTab(initialTab);
  }, [initialTab]);

  useEffect(() => {
    if (tab === 'schedules') {
      void Promise.all([
        client.executeOperation('cron.list', { input: {} }).catch(() => ({ lines: [] })),
        client.executeOperation('workflow.runs', { input: {} }).catch(() => ({ lines: [] })),
      ]).then(([cronRes, wfRes]) => {
        setSchedulesLines([...(cronRes.lines || []), ...(wfRes.lines || [])]);
      });
    } else if (tab === 'goals') {
      void client
        .executeOperation('goals.list', { input: {} })
        .then((res) => setGoalsLines(res.lines || []))
        .catch(() => setGoalsLines([]));
    } else if (tab === 'mesh') {
      void client
        .listNodeCapabilities()
        .then((res) =>
          setNodeCaps(
            Array.isArray(res.capabilities)
              ? (res.capabilities as Array<{ capability_id?: string; id?: string; owner_enabled?: boolean }>)
              : [],
          ),
        )
        .catch(() => setNodeCaps([]));
    }
  }, [client, tab]);

  const handlePauseReviewer = async () => {
    setNotice(null);
    try {
      const res = await client.pauseReviewer();
      setReviewerPaused(res.paused);
      setNotice({ kind: 'success', text: 'Action Reviewer paused.' });
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to pause reviewer' });
    }
  };

  const handleResumeReviewer = async () => {
    setNotice(null);
    try {
      const ch = await client.challengeReviewerResume();
      const proof = await client.bridge.signUnlockChallenge({
        domain: 'reviewer_resume',
        nonce: ch.nonce,
        deviceId: ch.device_id || me.device_id,
      });
      const res = await client.resumeReviewer(proof);
      setReviewerPaused(res.paused);
      setNotice({ kind: 'success', text: 'Action Reviewer resumed.' });
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to resume reviewer' });
    }
  };

  const handleUndoRule = async () => {
    if (!undoRuleId.trim()) return;
    setNotice(null);
    try {
      await client.undoReviewerRule(undoRuleId.trim(), 'operator_revoked_from_ops_hub');
      setUndoRuleId('');
      setNotice({ kind: 'success', text: 'Reviewer rule revoked.' });
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to undo reviewer rule' });
    }
  };

  const handlePanic = async () => {
    setNotice(null);
    try {
      await onDesktopPanic(panicSessionId);
      setNotice({ kind: 'success', text: 'Emergency Panic Abort dispatched.' });
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Panic abort failed' });
    }
  };

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 16 }} data-testid="operations-hub">
      <div className="card-header">
        <div>
          <h1 className="card-title">Operations Hub</h1>
          <p className="card-subtitle">
            Approvals &amp; Clarifications Inbox, Action Reviewer, Schedules &amp; Workflows, Goals, E2EE Mesh Nodes,
            and Desktop Panic Controls.
          </p>
        </div>
      </div>

      <nav className="settings-tabs" aria-label="Operations Hub tabs">
        {(
          [
            { id: 'inbox', label: `Inbox (${approvals.length + clarifications.length})` },
            { id: 'reviewer', label: 'Action Reviewer' },
            { id: 'schedules', label: 'Schedules & Workflows' },
            { id: 'goals', label: 'Goals' },
            { id: 'mesh', label: 'Devices & E2EE Mesh' },
            { id: 'panic', label: 'Desktop Panic' },
          ] as const
        ).map((item) => (
          <button
            key={item.id}
            type="button"
            className={`btn btn-sm ${tab === item.id ? 'btn-primary' : ''}`}
            aria-current={tab === item.id ? 'page' : undefined}
            onClick={() => setTab(item.id)}
          >
            {item.label}
          </button>
        ))}
      </nav>

      {notice && (
        <div className={`banner ${notice.kind === 'success' ? 'banner-success' : 'banner-danger'}`} role="status">
          <span>{notice.text}</span>
          <button type="button" className="btn btn-ghost btn-sm" onClick={() => setNotice(null)}>
            Dismiss
          </button>
        </div>
      )}

      {tab === 'inbox' && (
        <div className="card" data-testid="ops-inbox-tab">
          <div className="row-actions">
            <InboxIcon size={16} />
            <h2 className="card-title">Approvals &amp; Clarifications Inbox</h2>
          </div>
          {approvals.length === 0 && clarifications.length === 0 ? (
            <p className="card-subtitle">All caught up — no pending approvals or clarifications.</p>
          ) : (
            <TrustedApprovalOverlay
              approvals={approvals}
              clarifications={clarifications}
              onResolveApproval={onResolveApproval}
              onAnswerClarification={onAnswerClarification}
            />
          )}
        </div>
      )}

      {tab === 'reviewer' && (
        <div className="card" data-testid="ops-reviewer-tab">
          <div className="card-header">
            <div>
              <h2 className="card-title">Action Reviewer Control</h2>
              <p className="card-subtitle">
                Pause or hardware-verified resume the autonomous Action Reviewer, or undo an auto-learned rule.
              </p>
            </div>
            <span className={`badge ${reviewerPaused ? 'badge-warn' : 'badge-success'}`}>
              {reviewerPaused ? 'Paused' : 'Active'}
            </span>
          </div>

          <div className="row-actions">
            <button type="button" className="btn" onClick={() => void handlePauseReviewer()}>
              Pause Action Reviewer
            </button>
            <button type="button" className="btn btn-primary" onClick={() => void handleResumeReviewer()}>
              <FingerprintIcon size={15} />
              <span>Unlock &amp; Resume Reviewer</span>
            </button>
          </div>

          <div className="row-actions">
            <input
              className="input input-sm mono"
              aria-label="Reviewer Rule ID to Undo"
              placeholder="Rule ID (e.g. rule_123)"
              value={undoRuleId}
              onChange={(e) => setUndoRuleId(e.target.value)}
            />
            <button type="button" className="btn btn-sm" onClick={() => void handleUndoRule()} disabled={!undoRuleId.trim()}>
              Undo Rule
            </button>
          </div>
        </div>
      )}

      {tab === 'schedules' && (
        <div className="card" data-testid="ops-schedules-tab">
          <div className="row-actions">
            <ClockBellIcon size={16} />
            <h2 className="card-title">Schedules &amp; Workflows</h2>
          </div>
          {schedulesLines.length === 0 ? (
            <p className="card-subtitle">No active schedules or workflows reported by this node.</p>
          ) : (
            <div className="diff-list">
              {schedulesLines.map((line, i) => (
                <div key={i} className="mono" style={{ fontSize: 12.5 }}>
                  {line}
                </div>
              ))}
            </div>
          )}
        </div>
      )}

      {tab === 'goals' && (
        <div className="card" data-testid="ops-goals-tab">
          <h2 className="card-title">Operator Goals</h2>
          {goalsLines.length === 0 ? (
            <p className="card-subtitle">No durable operator goals active.</p>
          ) : (
            <div className="diff-list">
              {goalsLines.map((line, i) => (
                <div key={i} className="mono" style={{ fontSize: 12.5 }}>
                  {line}
                </div>
              ))}
            </div>
          )}
        </div>
      )}

      {tab === 'mesh' && (
        <div className="card" data-testid="ops-mesh-tab">
          <div className="card-header">
            <div>
              <h2 className="card-title">Paired Devices &amp; E2EE Mesh Sync</h2>
              <p className="card-subtitle">
                Single-leader fencing prevents standby nodes from duplicate cron or external side effects.
              </p>
            </div>
            <span className="badge badge-global mono">
              {me.mesh_status?.enabled
                ? `${me.mesh_status.role} · epoch ${me.mesh_status.fencing_epoch}`
                : 'Single Node'}
            </span>
          </div>

          <div className="grid-3">
            <div className="card card-compact">
              <span className="field-hint">This Device</span>
              <strong className="mono">{me.device_name}</strong>
              <span className="mono field-hint">{me.device_id}</span>
            </div>
            <div className="card card-compact">
              <span className="field-hint">Mesh Role</span>
              <strong className="row-actions">
                {me.mesh_status?.is_leader ? <GlobeIcon size={15} /> : <ServerNodeIcon size={15} />}
                <span>{me.mesh_status?.enabled ? me.mesh_status.role : 'standalone'}</span>
              </strong>
              <span className="field-hint">Peers: {me.mesh_status?.peer_count ?? 0}</span>
            </div>
            <div className="card card-compact">
              <span className="field-hint">Runtime Containment Profile</span>
              <strong className="mono">{me.profile || 'core'}</strong>
              <span className="field-hint">{me.safe_mode ? 'Safe Mode Active' : 'Normal Mode'}</span>
            </div>
          </div>

          {nodeCaps.length > 0 && (
            <div className="table-wrap">
              <table className="table">
                <thead>
                  <tr>
                    <th>Node Capability</th>
                    <th>Status</th>
                    <th />
                  </tr>
                </thead>
                <tbody>
                  {nodeCaps.map((cap, idx) => {
                    const capId = cap.capability_id || cap.id || `cap-${idx}`;
                    return (
                      <tr key={capId}>
                        <td className="mono">{capId}</td>
                        <td>
                          <span className={`badge ${cap.owner_enabled ? 'badge-success' : ''}`}>
                            {cap.owner_enabled ? 'Enabled' : 'Disabled'}
                          </span>
                        </td>
                        <td style={{ textAlign: 'right' }}>
                          <button
                            type="button"
                            className="btn btn-sm"
                            onClick={() => void client.toggleNodeCapability(capId, !cap.owner_enabled)}
                          >
                            {cap.owner_enabled ? 'Disable' : 'Enable'}
                          </button>
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            </div>
          )}
        </div>
      )}

      {tab === 'panic' && (
        <div className="card" style={{ borderColor: 'var(--danger-border)' }} data-testid="ops-panic-tab">
          <div className="row-actions">
            <ShieldAlertIcon size={18} />
            <h2 className="card-title">Desktop &amp; Automation Panic Control</h2>
          </div>
          <p className="card-subtitle">
            Immediately broadcasts <code className="mono">desktop.control.abort</code>, cancels active turns, and halts
            computer-use automation.
          </p>
          <div className="field">
            <label className="field-label" htmlFor="panic-session-id">
              Target Desktop Session ID
            </label>
            <input
              id="panic-session-id"
              className="input mono"
              value={panicSessionId}
              onChange={(e) => setPanicSessionId(e.target.value)}
            />
          </div>
          <div className="row-actions">
            <button type="button" className="btn btn-danger" onClick={() => void handlePanic()}>
              <AlertTriangleIcon size={16} />
              <span>Emergency Panic Abort</span>
            </button>
            <button
              type="button"
              className="btn"
              onClick={() => void client.pauseDesktopSession(panicSessionId)}
            >
              Pause Desktop Session
            </button>
            <button
              type="button"
              className="btn"
              onClick={() => void client.resumeDesktopSession(panicSessionId)}
            >
              Resume Desktop Session
            </button>
          </div>
        </div>
      )}
    </div>
  );
}
