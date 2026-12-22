import { useCallback, useEffect, useState } from 'react';
import type { AuraWorkspaceClient } from '../../api/client';
import type {
  HubFrame,
  NodeTarget,
  SessionListItem,
  WebMeResponse,
} from '../../api/types';
import {
  AlertTriangleIcon,
  ClockBellIcon,
  FingerprintIcon,
  MessageSquareIcon,
  RefreshIcon,
  ServerNodeIcon,
  ShieldAlertIcon,
} from '../../components/Icons';
import { PasskeyModal } from '../../components/PasskeyModal';
import { HealthEvolutionOpsPanel } from './HealthEvolutionOpsPanel';
import { MemoryVaultOpsPanel } from './MemoryVaultOpsPanel';
import {
  OPERATIONS_TABS,
  normalizeOpsTab,
  parseAmbientNodes,
  parseCronJobs,
  parseCronRuns,
  parseGoals,
  parseHandoffs,
  parseSmartHomeDevices,
  parseWorkflowProposals,
  parseWorkflowRuns,
  parseWorkflowWaitingStep,
  type AmbientNodeView,
  type CronJobView,
  type CronRunView,
  type GoalView,
  type HandoffView,
  type OpsTab,
  type SmartHomeDeviceView,
  type WorkflowProposalView,
  type WorkflowRunView,
} from './operationParsers';

export { OPERATIONS_TABS, normalizeOpsTab, type OpsTab };

interface OperationsHubScreenProps {
  client: AuraWorkspaceClient;
  me: WebMeResponse;
  initialTab?: OpsTab | string;
  nodeTargets?: NodeTarget[];
  sessions?: SessionListItem[];
  activeSessionId: string;
  latestDiagnosticsFrame?: HubFrame | null;
  onDesktopPanic: (sessionId: string) => Promise<void>;
  onChatOnNode?: (node: NodeTarget) => void;
  onContinueInChat?: (prompt: string) => void;
  onTargetsUpdated?: (targets: NodeTarget[]) => void;
  onOpenNodesSettings?: () => void;
}

function isComputeNodeTarget(node: NodeTarget): boolean {
  const platform = (node.os_platform || '').trim().toLowerCase();
  if (platform === 'web') {
    return false;
  }
  const role = (node.device_role || '').trim().toLowerCase();
  return role !== 'companion';
}

export function OperationsHubScreen({
  client,
  me,
  initialTab = 'schedules',
  nodeTargets,
  sessions = [],
  activeSessionId,
  latestDiagnosticsFrame,
  onDesktopPanic,
  onChatOnNode,
  onContinueInChat,
  onTargetsUpdated,
  onOpenNodesSettings,
}: OperationsHubScreenProps) {
  const [tab, setTab] = useState<OpsTab>(() => normalizeOpsTab(initialTab));
  const [activeNodesSubTab, setActiveNodesSubTab] = useState<'targets' | 'spatial' | 'smarthome'>('targets');

  const [cronJobs, setCronJobs] = useState<CronJobView[]>([]);
  const [cronRunsByJob, setCronRunsByJob] = useState<Record<string, CronRunView[]>>({});
  const [expandedCronId, setExpandedCronId] = useState<string | null>(null);

  const [workflowRuns, setWorkflowRuns] = useState<WorkflowRunView[]>([]);
  const [workflowProposals, setWorkflowProposals] = useState<WorkflowProposalView[]>([]);
  const [inspectedWorkflowLines, setInspectedWorkflowLines] = useState<{ title: string; lines: string[] } | null>(null);

  const [handoffs, setHandoffs] = useState<HandoffView[]>([]);
  const [handoffReplies, setHandoffReplies] = useState<Record<string, string>>({});

  const [goals, setGoals] = useState<GoalView[]>([]);
  const [inspectedGoalLines, setInspectedGoalLines] = useState<{ title: string; lines: string[] } | null>(null);

  const [targets, setTargets] = useState<NodeTarget[]>(() => (nodeTargets || []).filter(isComputeNodeTarget));
  const [ambientNodes, setAmbientNodes] = useState<AmbientNodeView[]>([]);
  const [smartHomeDevices, setSmartHomeDevices] = useState<SmartHomeDeviceView[]>([]);
  const [smartHomeStatusLines, setSmartHomeStatusLines] = useState<string[]>([]);

  const [loadingTab, setLoadingTab] = useState(false);
  const [busyKey, setBusyKey] = useState<string | null>(null);
  const [resumeTarget, setResumeTarget] = useState<NodeTarget | null>(null);
  const [selectedPanicSessionId, setSelectedPanicSessionId] = useState(() =>
    activeSessionId && !activeSessionId.includes('/') ? activeSessionId : 'desktop_active',
  );
  const [notice, setNotice] = useState<{ kind: 'success' | 'danger'; text: string } | null>(null);

  useEffect(() => {
    setTab(normalizeOpsTab(initialTab));
  }, [initialTab]);

  useEffect(() => {
    if (nodeTargets) {
      setTargets(nodeTargets.filter(isComputeNodeTarget));
    }
  }, [nodeTargets]);

  useEffect(() => {
    if (activeSessionId && !activeSessionId.includes('/') && !selectedPanicSessionId) {
      setSelectedPanicSessionId(activeSessionId);
    }
  }, [activeSessionId, selectedPanicSessionId]);

  const refreshSchedules = useCallback(async () => {
    setLoadingTab(true);
    try {
      const res = await client.executeOperation('cron.list', { input: {} });
      setCronJobs(parseCronJobs(res.data));
    } catch {
      setCronJobs([]);
    } finally {
      setLoadingTab(false);
    }
  }, [client]);

  const refreshWorkflows = useCallback(async () => {
    setLoadingTab(true);
    try {
      const [runsRes, propsRes] = await Promise.all([
        client.executeOperation('workflow.runs', { input: {} }).catch(() => null),
        client.executeOperation('workflow.proposals', { input: {} }).catch(() => null),
      ]);
      setWorkflowRuns(parseWorkflowRuns(runsRes?.data));
      setWorkflowProposals(parseWorkflowProposals(propsRes?.data));
    } finally {
      setLoadingTab(false);
    }
  }, [client]);

  const refreshHandoffs = useCallback(async () => {
    setLoadingTab(true);
    try {
      const res = await client.executeOperation('handoff.list', { input: {} });
      setHandoffs(parseHandoffs(res.data));
    } catch {
      setHandoffs([]);
    } finally {
      setLoadingTab(false);
    }
  }, [client]);

  const refreshGoals = useCallback(async () => {
    setLoadingTab(true);
    try {
      const res = await client.executeOperation('goals.list', { input: {} });
      setGoals(parseGoals(res.data));
    } catch {
      setGoals([]);
    } finally {
      setLoadingTab(false);
    }
  }, [client]);

  const refreshNodes = useCallback(async () => {
    setLoadingTab(true);
    try {
      const [list, ambientRes, homeStatusRes, homeListRes] = await Promise.all([
        client.listNodeTargets().catch(() => null),
        client.executeOperation('ambient.nodes-list', { input: {} }).catch(() => null),
        client.executeOperation('home.status', { input: {} }).catch(() => null),
        client.executeOperation('home.list', { input: { include_pending: true } }).catch(() => null),
      ]);
      if (list) {
        const compute = list.filter(isComputeNodeTarget);
        setTargets(compute);
        onTargetsUpdated?.(compute);
      }
      setAmbientNodes(parseAmbientNodes(ambientRes?.data));
      setSmartHomeStatusLines(homeStatusRes?.lines || []);
      setSmartHomeDevices(parseSmartHomeDevices(homeListRes?.data));
    } finally {
      setLoadingTab(false);
    }
  }, [client, onTargetsUpdated]);

  useEffect(() => {
    if (tab === 'schedules') {
      void refreshSchedules();
    } else if (tab === 'workflows') {
      void refreshWorkflows();
    } else if (tab === 'handoffs') {
      void refreshHandoffs();
    } else if (tab === 'goals') {
      void refreshGoals();
    } else if (tab === 'active_nodes') {
      void refreshNodes();
    }
  }, [tab, refreshSchedules, refreshWorkflows, refreshHandoffs, refreshGoals, refreshNodes]);

  const handleToggleCronHistory = async (job: CronJobView) => {
    if (expandedCronId === job.id) {
      setExpandedCronId(null);
      return;
    }
    setExpandedCronId(job.id);
    try {
      const res = await client.executeOperation('cron.runs', { input: { id: job.id, limit: 15 } });
      setCronRunsByJob((prev) => ({ ...prev, [job.id]: parseCronRuns(res.data) }));
    } catch {
      setCronRunsByJob((prev) => ({ ...prev, [job.id]: [] }));
    }
  };

  const handleCronAction = async (
    job: CronJobView,
    op: 'cron.run-now' | 'cron.pause' | 'cron.resume' | 'cron.confirm',
    successMsg: string,
  ) => {
    setNotice(null);
    setBusyKey(`cron:${job.id}:${op}`);
    try {
      if (op === 'cron.confirm') {
        await client.executeUnlockedOperation(op, { id: job.id }, { deviceId: me.device_id });
      } else {
        await client.executeOperation(op, { input: { id: job.id } });
      }
      setNotice({ kind: 'success', text: successMsg });
      await refreshSchedules();
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Schedule action failed.' });
    } finally {
      setBusyKey(null);
    }
  };

  const handleInspectWorkflow = async (run: WorkflowRunView) => {
    setNotice(null);
    setBusyKey(`wf-inspect:${run.id}`);
    try {
      const res = await client.executeOperation('workflow.inspect', { input: { run_id: run.id } });
      setInspectedWorkflowLines({ title: run.workflowName, lines: res.lines || [] });
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to inspect workflow.' });
    } finally {
      setBusyKey(null);
    }
  };

  const handleApproveWorkflowRun = async (run: WorkflowRunView) => {
    setNotice(null);
    setBusyKey(`wf-approve:${run.id}`);
    try {
      let stepId = run.currentStep.trim();
      if (!stepId) {
        const inspected = await client.executeOperation('workflow.inspect', { input: { run_id: run.id } });
        stepId = parseWorkflowWaitingStep(inspected.data);
      }
      if (!stepId) {
        setNotice({ kind: 'danger', text: `No waiting approval step found for "${run.workflowName}".` });
        return;
      }
      await client.executeUnlockedOperation(
        'workflow.approve',
        { run_id: run.id, step: stepId },
        { deviceId: me.device_id },
      );
      setNotice({ kind: 'success', text: `Approved suspended step "${stepId}" for "${run.workflowName}".` });
      await refreshWorkflows();
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to approve workflow.' });
    } finally {
      setBusyKey(null);
    }
  };

  const handleCancelWorkflowRun = async (run: WorkflowRunView) => {
    setNotice(null);
    setBusyKey(`wf-cancel:${run.id}`);
    try {
      await client.executeOperation('workflow.cancel', { input: { run_id: run.id } });
      setNotice({ kind: 'success', text: `Cancelled workflow "${run.workflowName}".` });
      await refreshWorkflows();
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to cancel workflow.' });
    } finally {
      setBusyKey(null);
    }
  };

  const handleProposalAction = async (prop: WorkflowProposalView, approve: boolean) => {
    setNotice(null);
    setBusyKey(`prop:${prop.id}`);
    try {
      if (approve) {
        await client.executeUnlockedOperation('workflow.proposal.approve', { id: prop.id }, { deviceId: me.device_id });
        setNotice({ kind: 'success', text: `Approved workflow proposal "${prop.name}".` });
      } else {
        await client.executeOperation('workflow.proposal.reject', { input: { id: prop.id } });
        setNotice({ kind: 'success', text: `Rejected workflow proposal "${prop.name}".` });
      }
      await refreshWorkflows();
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to update proposal.' });
    } finally {
      setBusyKey(null);
    }
  };

  const handleReplyHandoff = async (item: HandoffView) => {
    const text = (handoffReplies[item.session] || '').trim();
    if (!text) return;
    setNotice(null);
    setBusyKey(`ho-reply:${item.session}`);
    try {
      await client.executeOperation('handoff.reply', { input: { session: item.session, text } });
      setHandoffReplies((prev) => ({ ...prev, [item.session]: '' }));
      setNotice({ kind: 'success', text: 'Reply sent to handoff.' });
      await refreshHandoffs();
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to reply to handoff.' });
    } finally {
      setBusyKey(null);
    }
  };

  const handleReleaseHandoff = async (item: HandoffView) => {
    setNotice(null);
    setBusyKey(`ho-release:${item.session}`);
    try {
      await client.executeOperation('handoff.release', { input: { session: item.session } });
      setNotice({ kind: 'success', text: 'Released handoff back to Aura.' });
      await refreshHandoffs();
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Failed to release handoff.' });
    } finally {
      setBusyKey(null);
    }
  };

  const handleGoalAction = async (
    goal: GoalView,
    op: 'goals.show' | 'goals.pause' | 'goals.resume' | 'goals.check' | 'goals.approve' | 'goals.cancel',
    successMsg?: string,
  ) => {
    setNotice(null);
    setBusyKey(`goal:${goal.id}:${op}`);
    try {
      const unlocked = op === 'goals.approve' || op === 'goals.cancel';
      const input =
        op === 'goals.approve'
          ? { id: goal.id, digest: goal.pendingPlanDigest }
          : { id: goal.id };
      if (op === 'goals.approve' && !goal.pendingPlanDigest) {
        setNotice({ kind: 'danger', text: 'No pending plan digest to approve for this goal.' });
        return;
      }
      const res = unlocked
        ? await client.executeUnlockedOperation(op, input, { deviceId: me.device_id })
        : await client.executeOperation(op, { input });
      if (op === 'goals.show') {
        setInspectedGoalLines({ title: goal.title, lines: res.lines || [] });
      } else {
        if (successMsg) setNotice({ kind: 'success', text: successMsg });
        await refreshGoals();
      }
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Goal action failed.' });
    } finally {
      setBusyKey(null);
    }
  };

  const handleNodePanic = async (node: NodeTarget) => {
    setNotice(null);
    setBusyKey(`panic:${node.device_id}`);
    try {
      await client.panicNode(node.device_id, 'operator_panic_halt');
      const next = targets.map((t) => (t.device_id === node.device_id ? { ...t, panic_halted: true } : t));
      setTargets(next);
      onTargetsUpdated?.(next);
      setNotice({ kind: 'success', text: `Panic Halt sent to ${node.name}.` });
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Node panic halt failed' });
    } finally {
      setBusyKey(null);
    }
  };

  const handleConfirmResumeNode = async () => {
    if (!resumeTarget) return;
    const node = resumeTarget;
    setNotice(null);
    const preview = await client.previewOperation('nodes.resume', { device_id: node.device_id });
    const challenge =
      preview.unlock_challenge ||
      (await client.challengeOperation('nodes.resume', preview.request_digest, preview.preview_digest));
    const proof = await client.bridge.signUnlockChallenge({
      domain: 'operation',
      nonce: challenge.nonce,
      deviceId: challenge.device_id || me.device_id,
      operationId: 'nodes.resume',
      requestDigest: preview.request_digest,
      previewDigest: preview.preview_digest,
      webauthnOptions: challenge.webauthn_options || preview.webauthn_options,
    });
    await client.resumeNode(node.device_id, {
      request_digest: preview.request_digest,
      preview_digest: preview.preview_digest,
      unlock_proof: proof,
    });
    const next = targets.map((t) => (t.device_id === node.device_id ? { ...t, panic_halted: false } : t));
    setTargets(next);
    onTargetsUpdated?.(next);
    setResumeTarget(null);
    setNotice({ kind: 'success', text: `Resumed remote execution on ${node.name}.` });
  };

  const handleSmartHomeAction = async (
    key: string,
    opId: string,
    input: Record<string, unknown>,
    successMsg: string,
    unlocked = false,
  ) => {
    setNotice(null);
    setBusyKey(key);
    try {
      if (unlocked) {
        await client.executeUnlockedOperation(opId, input, { deviceId: me.device_id });
      } else {
        await client.executeOperation(opId, { input });
      }
      setNotice({ kind: 'success', text: successMsg });
      await refreshNodes();
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Smart Home action failed.' });
    } finally {
      setBusyKey(null);
    }
  };

  const handleDesktopPanicSubmit = async () => {
    const targetSession = (selectedPanicSessionId || 'desktop_active').trim();
    if (!targetSession || targetSession.includes('/')) {
      setNotice({
        kind: 'danger',
        text: 'Desktop session ID must not contain "/". Select the active desktop session.',
      });
      return;
    }
    setNotice(null);
    setBusyKey('desktop-panic');
    try {
      await onDesktopPanic(targetSession);
      setNotice({ kind: 'success', text: 'Emergency Desktop Panic stop sent.' });
    } catch (err) {
      setNotice({ kind: 'danger', text: err instanceof Error ? err.message : 'Desktop panic request failed.' });
    } finally {
      setBusyKey(null);
    }
  };

  return (
    <div style={{ display: 'flex', flexDirection: 'column', gap: 18 }} data-testid="operations-hub-screen">
      <div className="card">
        <div className="card-header">
          <div>
            <h1 className="card-title">Operations</h1>
            <p className="card-subtitle">
              Manage schedules, workflows, guest handoffs, goals, memory &amp; vault, connected nodes, and station health.
            </p>
          </div>
          {loadingTab && <span className="field-hint">Refreshing…</span>}
        </div>

        <div className="segmented" role="tablist" aria-label="Operations sections" style={{ flexWrap: 'wrap' }}>
          {OPERATIONS_TABS.map((t) => (
            <button
              key={t.id}
              type="button"
              role="tab"
              className="segmented-btn"
              aria-selected={tab === t.id}
              onClick={() => setTab(t.id)}
              data-testid={`ops-tab-${t.id}`}
            >
              {t.label}
            </button>
          ))}
        </div>
      </div>

      {notice && (
        <div className={`banner ${notice.kind === 'danger' ? 'banner-danger' : 'banner-success'}`} role="status">
          <span>{notice.text}</span>
          <button type="button" className="btn btn-ghost btn-sm" onClick={() => setNotice(null)}>
            Dismiss
          </button>
        </div>
      )}

      {tab === 'schedules' && (
        <div className="card" data-testid="ops-schedules-tab">
          <div className="card-header">
            <div className="row-actions">
              <ClockBellIcon size={16} />
              <div>
                <h2 className="card-title">Schedules ({cronJobs.length})</h2>
                <p className="card-subtitle">Recurring jobs and briefs. Run immediately, pause/resume, or inspect past runs.</p>
              </div>
            </div>
            <button type="button" className="btn btn-sm" onClick={() => void refreshSchedules()} disabled={loadingTab}>
              <RefreshIcon size={14} />
              <span>Refresh</span>
            </button>
          </div>
          {cronJobs.length === 0 ? (
            <p className="card-subtitle">
              No scheduled jobs configured yet. Ask Aura in Chat to schedule a daily brief or recurring reminder.
            </p>
          ) : (
            <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
              {cronJobs.map((job) => (
                <div key={job.id} className="card card-compact" data-testid={`cron-job-${job.id}`}>
                  <div className="card-header">
                    <div>
                      <strong>{job.name}</strong>
                      <div className="field-hint">
                        {job.schedule || 'Scheduled'}{job.timezone ? ` (${job.timezone})` : ''}
                        {job.nextFire ? ` · Next: ${job.nextFire}` : ''}
                      </div>
                      {job.prompt && <div style={{ fontSize: 12.5, marginTop: 4 }}>{job.prompt}</div>}
                    </div>
                    <div className="row-actions" style={{ flexWrap: 'wrap' }}>
                      <span className={`badge ${job.paused ? 'badge-warn' : 'badge-success'}`}>
                        {job.paused ? 'Paused' : job.state}
                      </span>
                      {job.tainted && (
                        <button
                          type="button"
                          className="btn btn-primary btn-sm"
                          disabled={busyKey !== null}
                          onClick={() => void handleCronAction(job, 'cron.confirm', `Confirmed schedule "${job.name}".`)}
                        >
                          Confirm
                        </button>
                      )}
                      <button
                        type="button"
                        className="btn btn-sm"
                        disabled={busyKey !== null}
                        onClick={() => void handleCronAction(job, 'cron.run-now', `Triggered "${job.name}" now.`)}
                        data-testid={`cron-run-now-${job.id}`}
                      >
                        Run Now
                      </button>
                      <button
                        type="button"
                        className="btn btn-sm"
                        disabled={busyKey !== null}
                        onClick={() =>
                          void handleCronAction(
                            job,
                            job.paused ? 'cron.resume' : 'cron.pause',
                            job.paused ? `Resumed "${job.name}".` : `Paused "${job.name}".`,
                          )
                        }
                      >
                        {job.paused ? 'Resume' : 'Pause'}
                      </button>
                      <button
                        type="button"
                        className="btn btn-sm"
                        onClick={() => void handleToggleCronHistory(job)}
                      >
                        {expandedCronId === job.id ? 'Hide Runs' : 'Run History'}
                      </button>
                      {onContinueInChat && (
                        <button
                          type="button"
                          className="btn btn-sm"
                          onClick={() => onContinueInChat(`Let's review or adjust schedule "${job.name}" (${job.schedule}).`)}
                        >
                          <MessageSquareIcon size={13} />
                          <span>Continue in Chat</span>
                        </button>
                      )}
                    </div>
                  </div>
                  {expandedCronId === job.id && (
                    <div className="diff-list" style={{ marginTop: 8 }}>
                      {(cronRunsByJob[job.id] || []).length === 0 ? (
                        <span className="field-hint">No recent runs recorded for this schedule.</span>
                      ) : (
                        (cronRunsByJob[job.id] || []).map((run) => (
                          <div key={run.id} className="diff-row">
                            <div className="row-actions" style={{ justifyContent: 'space-between' }}>
                              <span className="badge">{run.status}</span>
                              <span className="field-hint">{run.scheduledFor || run.finishedAt}</span>
                            </div>
                            {(run.summary || run.error) && (
                              <div style={{ fontSize: 12.5 }}>{run.error || run.summary}</div>
                            )}
                          </div>
                        ))
                      )}
                    </div>
                  )}
                </div>
              ))}
            </div>
          )}
        </div>
      )}

      {tab === 'workflows' && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }} data-testid="ops-workflows-tab">
          <div className="card">
            <div className="card-header">
              <div>
                <h2 className="card-title">Workflow Runs ({workflowRuns.length})</h2>
                <p className="card-subtitle">Inspect running or suspended multi-step workflows and approve waiting steps.</p>
              </div>
              <button type="button" className="btn btn-sm" onClick={() => void refreshWorkflows()} disabled={loadingTab}>
                <RefreshIcon size={14} />
                <span>Refresh</span>
              </button>
            </div>
            {workflowRuns.length === 0 ? (
              <p className="card-subtitle">No workflow runs recorded yet.</p>
            ) : (
              workflowRuns.map((run) => (
                <div key={run.id} className="card card-compact" data-testid={`workflow-run-${run.id}`}>
                  <div className="card-header">
                    <div>
                      <strong>{run.workflowName}</strong>
                      {run.summary && <div className="field-hint">{run.summary}</div>}
                    </div>
                    <div className="row-actions">
                      <span className={`badge ${run.waitingApproval ? 'badge-warn' : ''}`}>{run.status}</span>
                      <button type="button" className="btn btn-sm" onClick={() => void handleInspectWorkflow(run)}>
                        Inspect Steps
                      </button>
                      {run.waitingApproval && (
                        <button
                          type="button"
                          className="btn btn-primary btn-sm"
                          disabled={busyKey !== null}
                          onClick={() => void handleApproveWorkflowRun(run)}
                          data-testid={`workflow-approve-${run.id}`}
                        >
                          Approve
                        </button>
                      )}
                      {run.status.toLowerCase() !== 'succeeded' && run.status.toLowerCase() !== 'cancelled' && (
                        <button
                          type="button"
                          className="btn btn-danger btn-sm"
                          disabled={busyKey !== null}
                          onClick={() => void handleCancelWorkflowRun(run)}
                        >
                          Cancel
                        </button>
                      )}
                    </div>
                  </div>
                </div>
              ))
            )}
            {inspectedWorkflowLines && (
              <div className="card card-compact" style={{ background: 'var(--bg-subtle)' }}>
                <div className="card-header">
                  <strong>{inspectedWorkflowLines.title} — Steps</strong>
                  <button type="button" className="btn btn-ghost btn-sm" onClick={() => setInspectedWorkflowLines(null)}>
                    Close
                  </button>
                </div>
                {inspectedWorkflowLines.lines.map((line, i) => (
                  <div key={i} style={{ fontSize: 12.5 }}>
                    {line}
                  </div>
                ))}
              </div>
            )}
          </div>

          <div className="card">
            <h3 className="card-title">Workflow Proposals ({workflowProposals.length})</h3>
            {workflowProposals.length === 0 ? (
              <p className="card-subtitle">No generated workflow proposals waiting for review.</p>
            ) : (
              workflowProposals.map((prop) => (
                <div key={prop.id} className="card card-compact" data-testid={`workflow-proposal-${prop.id}`}>
                  <div className="card-header">
                    <div>
                      <strong>{prop.name}</strong>
                      {prop.summary && <div className="field-hint">{prop.summary}</div>}
                    </div>
                    <div className="row-actions">
                      <span className="badge">{prop.status}</span>
                      {(prop.status.toLowerCase() === 'pending' || prop.status.toLowerCase() === 'proposed') && (
                        <>
                          <button
                            type="button"
                            className="btn btn-primary btn-sm"
                            disabled={busyKey !== null}
                            onClick={() => void handleProposalAction(prop, true)}
                          >
                            Approve
                          </button>
                          <button
                            type="button"
                            className="btn btn-danger btn-sm"
                            disabled={busyKey !== null}
                            onClick={() => void handleProposalAction(prop, false)}
                          >
                            Reject
                          </button>
                        </>
                      )}
                    </div>
                  </div>
                </div>
              ))
            )}
          </div>
        </div>
      )}

      {tab === 'handoffs' && (
        <div className="card" data-testid="ops-handoffs-tab">
          <div className="card-header">
            <div>
              <h2 className="card-title">Handoffs ({handoffs.length})</h2>
              <p className="card-subtitle">External channel conversations escalated to you. Reply directly or release back to Aura.</p>
            </div>
            <button type="button" className="btn btn-sm" onClick={() => void refreshHandoffs()} disabled={loadingTab}>
              <RefreshIcon size={14} />
              <span>Refresh</span>
            </button>
          </div>
          {handoffs.length === 0 ? (
            <p className="card-subtitle">No open guest or channel handoffs right now.</p>
          ) : (
            handoffs.map((item) => (
              <div key={item.session} className="card card-compact" data-testid={`handoff-card-${item.session}`}>
                <div className="card-header">
                  <div>
                    <strong>{item.channel || item.persona || 'Channel Handoff'}</strong>
                    {item.principal && <span className="field-hint"> · {item.principal}</span>}
                    {item.summary && <div style={{ fontSize: 13, marginTop: 4 }}>{item.summary}</div>}
                  </div>
                  <button
                    type="button"
                    className="btn btn-sm"
                    disabled={busyKey !== null}
                    onClick={() => void handleReleaseHandoff(item)}
                  >
                    Release
                  </button>
                </div>
                <div className="row-actions">
                  <input
                    className="input input-sm"
                    aria-label={`Reply to handoff ${item.session}`}
                    placeholder="Write a direct reply..."
                    value={handoffReplies[item.session] || ''}
                    onChange={(e) => setHandoffReplies((prev) => ({ ...prev, [item.session]: e.target.value }))}
                  />
                  <button
                    type="button"
                    className="btn btn-primary btn-sm"
                    disabled={busyKey !== null || !(handoffReplies[item.session] || '').trim()}
                    onClick={() => void handleReplyHandoff(item)}
                  >
                    Reply
                  </button>
                </div>
              </div>
            ))
          )}
        </div>
      )}

      {tab === 'goals' && (
        <div className="card" data-testid="ops-goals-tab">
          <div className="card-header">
            <div>
              <h2 className="card-title">Goals ({goals.length})</h2>
              <p className="card-subtitle">Durable multi-session objectives with progress checks, plans, and spend budgets.</p>
            </div>
            <button type="button" className="btn btn-sm" onClick={() => void refreshGoals()} disabled={loadingTab}>
              <RefreshIcon size={14} />
              <span>Refresh</span>
            </button>
          </div>
          {goals.length === 0 ? (
            <p className="card-subtitle">
              No active goals yet. Tell Aura in Chat about a multi-step goal you want tracked over time.
            </p>
          ) : (
            goals.map((goal) => {
              const isPaused = goal.status.toLowerCase() === 'paused';
              return (
                <div key={goal.id} className="card card-compact" data-testid={`goal-card-${goal.id}`}>
                  <div className="card-header">
                    <div>
                      <strong>{goal.title}</strong>
                      <div className="field-hint">
                        Status: {goal.status}
                        {goal.deadlineAt ? ` · Due ${goal.deadlineAt}` : ''}
                        {goal.budgetMicros > 0 ? ` · Budget $${(goal.budgetMicros / 1_000_000).toFixed(2)}` : ''}
                      </div>
                      {goal.summary && <div style={{ fontSize: 12.5, marginTop: 4 }}>{goal.summary}</div>}
                    </div>
                    <div className="row-actions" style={{ flexWrap: 'wrap' }}>
                      <button type="button" className="btn btn-sm" onClick={() => void handleGoalAction(goal, 'goals.show')}>
                        Details
                      </button>
                      <button
                        type="button"
                        className="btn btn-sm"
                        disabled={busyKey !== null}
                        onClick={() => void handleGoalAction(goal, 'goals.check', `Checked progress for "${goal.title}".`)}
                      >
                        Check Now
                      </button>
                      <button
                        type="button"
                        className="btn btn-sm"
                        disabled={busyKey !== null}
                        onClick={() =>
                          void handleGoalAction(
                            goal,
                            isPaused ? 'goals.resume' : 'goals.pause',
                            isPaused ? `Resumed goal "${goal.title}".` : `Paused goal "${goal.title}".`,
                          )
                        }
                      >
                        {isPaused ? 'Resume' : 'Pause'}
                      </button>
                      {goal.pendingPlanDigest && (
                        <button
                          type="button"
                          className="btn btn-primary btn-sm"
                          disabled={busyKey !== null}
                          onClick={() =>
                            void handleGoalAction(goal, 'goals.approve', `Approved plan for "${goal.title}".`)
                          }
                        >
                          Approve Plan
                        </button>
                      )}
                      {goal.status.toLowerCase() !== 'cancelled' && goal.status.toLowerCase() !== 'completed' && (
                        <button
                          type="button"
                          className="btn btn-danger btn-sm"
                          disabled={busyKey !== null}
                          onClick={() => void handleGoalAction(goal, 'goals.cancel', `Cancelled goal "${goal.title}".`)}
                        >
                          Cancel
                        </button>
                      )}
                      {onContinueInChat && (
                        <button
                          type="button"
                          className="btn btn-sm"
                          onClick={() => onContinueInChat(`Let's review progress on my goal "${goal.title}".`)}
                        >
                          <MessageSquareIcon size={13} />
                          <span>Continue in Chat</span>
                        </button>
                      )}
                    </div>
                  </div>
                </div>
              );
            })
          )}
          {inspectedGoalLines && (
            <div className="card card-compact" style={{ background: 'var(--bg-subtle)' }}>
              <div className="card-header">
                <strong>{inspectedGoalLines.title}</strong>
                <button type="button" className="btn btn-ghost btn-sm" onClick={() => setInspectedGoalLines(null)}>
                  Close
                </button>
              </div>
              {inspectedGoalLines.lines.map((line, i) => (
                <div key={i} style={{ fontSize: 12.5 }}>
                  {line}
                </div>
              ))}
            </div>
          )}
        </div>
      )}

      {tab === 'memory_vault' && <MemoryVaultOpsPanel client={client} deviceId={me.device_id} />}

      {tab === 'active_nodes' && (
        <div style={{ display: 'flex', flexDirection: 'column', gap: 14 }} data-testid="ops-nodes-tab">
          <div className="segmented" role="tablist" aria-label="Active Nodes sub-views">
            <button type="button" role="tab" className="segmented-btn" aria-selected={activeNodesSubTab === 'targets'} onClick={() => setActiveNodesSubTab('targets')}>
              Remote Targets ({targets.length})
            </button>
            <button type="button" role="tab" className="segmented-btn" aria-selected={activeNodesSubTab === 'spatial'} onClick={() => setActiveNodesSubTab('spatial')}>
              Spatial Bus ({ambientNodes.length})
            </button>
            <button type="button" role="tab" className="segmented-btn" aria-selected={activeNodesSubTab === 'smarthome'} onClick={() => setActiveNodesSubTab('smarthome')}>
              Smart Home ({smartHomeDevices.length})
            </button>
          </div>

          {activeNodesSubTab === 'targets' && (
            <>
              <div className="card">
                <div className="card-header">
                  <div>
                    <h2 className="card-title">Remote Compute Nodes ({targets.length})</h2>
                    <p className="card-subtitle">
                      Start chats on paired workstations or trigger an instant Panic Halt on any node.
                    </p>
                  </div>
                  <div className="row-actions">
                    <button type="button" className="btn btn-sm" onClick={() => void refreshNodes()} disabled={loadingTab}>
                      <RefreshIcon size={14} />
                      <span>Refresh</span>
                    </button>
                    {onOpenNodesSettings && (
                      <button type="button" className="btn btn-primary btn-sm" onClick={onOpenNodesSettings}>
                        Add Node
                      </button>
                    )}
                  </div>
                </div>

                {targets.length === 0 ? (
                  <p className="card-subtitle">No remote compute nodes paired yet.</p>
                ) : (
                  <div style={{ display: 'flex', flexDirection: 'column', gap: 10 }}>
                    {targets.map((node) => (
                      <div key={node.device_id} className="card card-compact" data-testid={`active-node-card-${node.device_id}`}>
                        <div className="card-header">
                          <div className="row-actions">
                            <ServerNodeIcon size={16} />
                            <strong>{node.name}</strong>
                            <span className="badge">{node.os_platform}</span>
                            {node.sandbox_posture && <span className="badge mono">{node.sandbox_posture}</span>}
                            <span className={`badge ${node.online ? 'badge-success' : ''}`}>
                              {node.online ? 'Online' : 'Offline'}
                            </span>
                            {node.panic_halted && <span className="badge badge-danger">Panic Halted</span>}
                          </div>
                          <div className="row-actions">
                            {onChatOnNode && (
                              <button
                                type="button"
                                className="btn btn-sm"
                                disabled={!node.online || node.panic_halted}
                                onClick={() => onChatOnNode(node)}
                                data-testid={`chat-on-node-${node.device_id}`}
                              >
                                <MessageSquareIcon size={14} />
                                <span>Chat on Node</span>
                              </button>
                            )}
                            {!node.panic_halted ? (
                              <button
                                type="button"
                                className="btn btn-danger btn-sm"
                                disabled={busyKey === `panic:${node.device_id}`}
                                onClick={() => void handleNodePanic(node)}
                                data-testid={`panic-halt-node-${node.device_id}`}
                              >
                                <ShieldAlertIcon size={14} />
                                <span>Panic Halt</span>
                              </button>
                            ) : (
                              <button
                                type="button"
                                className="btn btn-primary btn-sm"
                                onClick={() => setResumeTarget(node)}
                                data-testid={`resume-node-${node.device_id}`}
                              >
                                <FingerprintIcon size={14} />
                                <span>Resume</span>
                              </button>
                            )}
                          </div>
                        </div>
                        {node.workspaces && node.workspaces.length > 0 && (
                          <div className="field-hint" style={{ fontSize: 12 }}>
                            Folders: {node.workspaces.map((w) => w.workspace_alias || w.label).filter(Boolean).join(', ')}
                          </div>
                        )}
                      </div>
                    ))}
                  </div>
                )}
              </div>

              <div className="card" data-testid="ops-desktop-panic-bar">
                <div className="card-header">
                  <div>
                    <h3 className="card-title">Desktop Control Emergency Stop</h3>
                    <p className="card-subtitle">
                      Immediately halt an active desktop automation session if mouse or keyboard control needs to stop.
                    </p>
                  </div>
                </div>
                <div className="row-actions" style={{ flexWrap: 'wrap' }}>
                  <select
                    className="select select-sm"
                    aria-label="Select session for emergency desktop stop"
                    value={selectedPanicSessionId}
                    onChange={(e) => setSelectedPanicSessionId(e.target.value)}
                  >
                    <option value="desktop_active">Active desktop automation session</option>
                    {sessions
                      .filter((s) => !s.id.includes('/'))
                      .slice(0, 15)
                      .map((s) => (
                        <option key={s.id} value={s.id}>
                          {s.title || s.id}
                        </option>
                      ))}
                  </select>
                  <button
                    type="button"
                    className="btn btn-danger btn-sm"
                    disabled={busyKey !== null}
                    onClick={() => void handleDesktopPanicSubmit()}
                  >
                    <AlertTriangleIcon size={14} />
                    <span>Emergency Desktop Stop</span>
                  </button>
                </div>
              </div>
            </>
          )}

          {activeNodesSubTab === 'spatial' && (
            <div className="card">
              <h3 className="card-title">Spatial Bus &amp; Ambient Nodes ({ambientNodes.length})</h3>
              {ambientNodes.length === 0 ? (
                <p className="card-subtitle">No ambient sensor or spatial nodes connected.</p>
              ) : (
                ambientNodes.map((node) => (
                  <div key={node.id} className="card card-compact">
                    <div className="card-header">
                      <div>
                        <strong>{node.name}</strong>
                        {node.room && <span className="field-hint"> · {node.room}</span>}
                      </div>
                      <span className="badge">{node.status}</span>
                    </div>
                  </div>
                ))
              )}
            </div>
          )}

          {activeNodesSubTab === 'smarthome' && (
            <div className="card">
              <div className="card-header">
                <div>
                  <h3 className="card-title">Smart Home ({smartHomeDevices.length})</h3>
                  <p className="card-subtitle">Sync devices, manage the allowlist, and inspect smart home status.</p>
                </div>
                <button
                  type="button"
                  className="btn btn-sm"
                  disabled={busyKey !== null}
                  onClick={() => void handleSmartHomeAction('home-sync', 'home.devices-sync', {}, 'Synced smart home devices.')}
                >
                  Sync Devices
                </button>
              </div>
              {smartHomeStatusLines.length > 0 && (
                <div className="field-hint">{smartHomeStatusLines.slice(0, 3).join(' · ')}</div>
              )}
              {smartHomeDevices.length === 0 ? (
                <p className="card-subtitle">No smart home devices configured yet.</p>
              ) : (
                smartHomeDevices.map((dev) => (
                  <div key={dev.id} className="card card-compact">
                    <div className="card-header">
                      <div>
                        <strong>{dev.name}</strong>{' '}
                        <span className="field-hint">
                          {dev.domain}{dev.area ? ` · ${dev.area}` : ''}
                        </span>
                      </div>
                      <div className="row-actions">
                        <span className="badge">{dev.state}</span>
                        <button
                          type="button"
                          className="btn btn-sm"
                          disabled={busyKey !== null}
                          onClick={() =>
                            void handleSmartHomeAction(
                              `home-allow:${dev.id}`,
                              dev.allowed ? 'home.devices-revoke' : 'home.devices-allow',
                              dev.allowed ? { entity_id: dev.id } : { entity_id: dev.id, access_mode: 'control' },
                              dev.allowed ? `Removed ${dev.name} from allowlist.` : `Allowed ${dev.name}.`,
                              !dev.allowed,
                            )
                          }
                        >
                          {dev.allowed ? 'Revoke' : 'Allow'}
                        </button>
                      </div>
                    </div>
                  </div>
                ))
              )}
            </div>
          )}
        </div>
      )}

      {tab === 'health_evolution' && (
        <HealthEvolutionOpsPanel
          client={client}
          deviceId={me.device_id}
          latestDiagnosticsFrame={latestDiagnosticsFrame}
        />
      )}

      <PasskeyModal
        open={Boolean(resumeTarget)}
        title={`Resume Remote Node ${resumeTarget?.name || ''}`}
        description="Verify with your Passkey to clear Panic Halt and resume remote execution on this node."
        reasons={['node_resume']}
        diffs={[]}
        confirmLabel="Verify & Resume Node"
        onConfirm={handleConfirmResumeNode}
        onCancel={() => setResumeTarget(null)}
      />
    </div>
  );
}
